package ingestion

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"

	"huikan/internal/calendar"
	"huikan/internal/httpx"
	"huikan/internal/ledger"
)

func (s *Service) ImportIBKR(w http.ResponseWriter, r *http.Request) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "multipart/form-data" || r.Header.Get("X-IBKR-Import") != "1" {
		httpx.WriteError(w, http.StatusBadRequest, "请通过导入入口上传 IBKR XML 文件")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, UploadLimit)
	reader, err := r.MultipartReader()
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "上传格式无效")
		return
	}

	var result ImportResult
	var fills []Fill
	seen := make(map[[2]string]Execution)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "读取上传失败，请检查文件，总大小上限为 20 MB")
			return
		}
		if part.FormName() != "files" || part.FileName() == "" {
			httpx.WriteError(w, http.StatusBadRequest, "请上传一个或多个 XML 文件")
			return
		}
		data, err := io.ReadAll(part)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "读取文件失败，总大小上限为 20 MB")
			return
		}
		fileFills, skipped, err := ParseIBKR(data, seen)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, fmt.Sprintf("%s：%s", part.FileName(), err))
			return
		}
		fills = append(fills, fileFills...)
		result.Skipped += skipped
	}
	if len(fills) == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "未找到可导入的美元期权成交明细，请检查 Flex Query 的字段和 Executions 设置")
		return
	}
	s.FinishIBKRImport(w, r, fills, seen, result, nil)
}

func (s *Service) FinishIBKRImport(w http.ResponseWriter, r *http.Request, fills []Fill, seen map[[2]string]Execution, result ImportResult, syncRange *calendar.Range, ids ...string) {
	if seen != nil {
		for i := range fills {
			fills[i].Source = seen[[2]string{fills[i].Source.Account, fills[i].ID}]
		}
	}
	if snap := directFlex(r); snap.revision > 0 && syncRange != nil {
		ctx := r.Context()
		err := s.commitDirect(ctx, "trades", tradeProof(ids, *syncRange), func(tx *sql.Tx, changes *TradeChanges) error {
			return applyOnlineTrades(ctx, tx, snap, *syncRange, ids, fills, &result, changes)
		})
		finishTradeResponse(w, result, err)
		return
	}
	items, open, pending, err := matchIBKR(fills)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	result.OpenContracts = open
	result.Pending = pending
	err = s.saveIBKR(r.Context(), items, &result, syncRange, r.Header.Get("X-IBKR-Preview") == "1")
	finishTradeResponse(w, result, err)
}

func finishTradeResponse(w http.ResponseWriter, result ImportResult, err error) {
	if err != nil {
		if errors.Is(err, ledger.ErrConflictingMatch) {
			httpx.WriteError(w, http.StatusConflict, err.Error())
			return
		}
		log.Printf("import IBKR trades: %v", err)
		httpx.WriteError(w, http.StatusInternalServerError, "导入保存失败，请重试")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}
