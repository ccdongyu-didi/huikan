package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	"huikan/internal/review"
	"huikan/internal/tradeapp"
)

const groupsPath = "/api/review-groups"

// Compatibility snapshot for older pages. A read must never combine
// the old lots with a group saved by a later import or an adjustment.
func (s *service) groupedTradeSnapshot(ctx context.Context) ([]ratedTrade, []*review.Group, error) {
	trades, groups, _, err := s.tradeFacts(ctx, true, nil)
	if err != nil {
		return nil, nil, err
	}
	if len(groups) > 0 {
		dates := make(map[string]string, len(trades))
		lotIDs := map[string][]string{}
		for _, row := range trades {
			lotIDs[row.ClosingKey] = append(lotIDs[row.ClosingKey], row.ID)
			if old, ok := dates[row.ClosingKey]; ok && old != row.Date {
				dates[row.ClosingKey] = ""
			} else {
				dates[row.ClosingKey] = row.Date
			}
		}
		for _, g := range groups {
			if !g.ValidSize() {
				return nil, nil, review.ErrStale
			}
			for _, ref := range g.Members {
				g.LotIDs = append(g.LotIDs, lotIDs[ref]...)
				if dates[ref] != g.Date || g.Automatic && len(g.LotIDs) < 2 {
					return nil, nil, review.ErrStale
				}
			}
		}
	}
	return trades, groups, nil
}

// A UI rollback leaves transaction guards and evidence maintenance in place.
func reviewGroupsEnabled() bool { return os.Getenv("HUIKAN_REVIEW_GROUPS") != "0" }

func checkReviewScope(w http.ResponseWriter, r *http.Request, u identity) bool {
	if u.ID == 0 && !u.Guest {
		writeError(w, 401, "请重新登录")
		return false
	}
	if u.Guest || !u.Available {
		writeError(w, 403, "当前空间不支持分组复盘")
		return false
	}
	if len(r.Header.Values("X-Workspace")) != 1 || r.Header.Get("X-Workspace") == "" {
		writeError(w, 403, "请从当前工作台打开分组复盘")
		return false
	}
	if r.Header.Get("X-Workspace") != u.Scope() {
		w.Header().Set("X-Workspace-Changed", "1")
		writeError(w, 409, "工作台已切换，请刷新")
		return false
	}
	if u.Demo {
		writeError(w, 403, "示例空间只支持逐笔复盘")
		return false
	}
	return true
}

func (s *service) reviewGroups(w http.ResponseWriter, r *http.Request) {
	u, _ := r.Context().Value(workspaceIdentity{}).(identity)
	if !checkReviewScope(w, r, u) {
		return
	}
	if !reviewGroupsEnabled() {
		http.NotFound(w, r)
		return
	}
	if s.demo || u.Admin == s.member {
		writeError(w, 403, "当前空间不支持分组复盘")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	svc := s.trading()
	var value any
	var err error
	switch r.Method {
	case "GET":
		q, e := url.ParseQuery(r.URL.RawQuery)
		if e != nil || len(q["date"]) != 1 || len(q["account"]) > 1 || len(q) != 1+len(q["account"]) {
			writeError(w, 400, "请指定一个美东平仓日和可选账户")
			return
		}
		value, err = svc.Day(ctx, tradeapp.Scope{Date: q.Get("date"), Account: q.Get("account")})
	case "PUT", "PATCH":
		if r.URL.RawQuery != "" {
			writeError(w, 400, "写入范围须随正文提交")
			return
		}
		var put tradeapp.Adjustment
		var patch tradeapp.Edit
		var input any = &put
		if r.Method == "PATCH" {
			input = &patch
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(input) != nil || decoder.Decode(new(any)) != io.EOF {
			writeError(w, 400, "请提供完整的复盘调整或组评字段")
			return
		}
		if r.Method == "PATCH" {
			value, err = svc.Edit(ctx, patch)
		} else {
			value, err = svc.Adjust(ctx, put)
		}
	default:
		methodNotAllowed(w, "GET", "PUT", "PATCH")
		return
	}
	var invalid tradeapp.Invalid
	switch {
	case err == nil:
		writeJSON(w, 200, value)
	case errors.As(err, &invalid):
		writeError(w, 400, err.Error())
	case errors.Is(err, review.ErrStale):
		writeError(w, 409, err.Error())
	case errors.Is(err, tradeapp.ErrUnavailable):
		writeError(w, 404, err.Error())
	case ctx.Err() != nil || errors.Is(err, review.ErrNotReady):
		writeError(w, 503, "复盘资料暂时不可用，请刷新重试")
	default:
		log.Printf("review groups %s: %T", r.Method, err)
		writeError(w, 500, "分组复盘操作失败，请刷新后核对")
	}
}
