package workbench

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const ibkrUploadLimit = 20 << 20

type ibkrExecution struct {
	Account            string `xml:"accountId,attr"`
	Contract           string `xml:"conid,attr"`
	ID                 string `xml:"tradeID,attr"`
	Category           string `xml:"assetCategory,attr"`
	Currency           string `xml:"currency,attr"`
	CommissionCurrency string `xml:"ibCommissionCurrency,attr"`
	Level              string `xml:"levelOfDetail,attr"`
	Underlying         string `xml:"underlyingSymbol,attr"`
	Expiry             string `xml:"expiry,attr"`
	Strike             string `xml:"strike,attr"`
	Right              string `xml:"putCall,attr"`
	Multiplier         string `xml:"multiplier,attr"`
	DateTime           string `xml:"dateTime,attr"`
	TradeDate          string `xml:"tradeDate,attr"`
	Action             string `xml:"buySell,attr"`
	Position           string `xml:"openCloseIndicator,attr"`
	Quantity           string `xml:"quantity,attr"`
	Price              string `xml:"tradePrice,attr"`
	Commission         string `xml:"ibCommission,attr"`
	Taxes              string `xml:"taxes,attr"`
	Realized           string `xml:"fifoPnlRealized,attr"`
	Notes              string `xml:"notes,attr"`
}

type ibkrReport struct {
	XMLName    xml.Name `xml:"FlexQueryResponse"`
	Statements []struct {
		Account string `xml:"accountId,attr"`
		From    string `xml:"fromDate,attr"`
		To      string `xml:"toDate,attr"`
		Trades  *struct {
			Rows []ibkrExecution `xml:"Trade"`
		} `xml:"Trades"`
	} `xml:"FlexStatements>FlexStatement"`
}

type ibkrFill struct {
	source           ibkrExecution
	key              [2]string
	id               string
	at               time.Time
	item             trade
	feePerContract   float64
	brokerSettlement bool
}

type ibkrClosedTrade struct {
	trade
	closeID string
	account string
}

func ibkrCloseKey(account, executionID string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(account+"\x00"+executionID)))
}

var errIBKRConflictingMatch = errors.New("平仓成交与上次导入的配对结果不同，请使用包含相同开仓历史的报表")

type ibkrPendingTrade struct {
	TradeID  string  `json:"tradeId"`
	Asset    string  `json:"asset"`
	Date     string  `json:"date"`
	Quantity float64 `json:"quantity"`
}

type ibkrMatchConflict struct {
	Asset    string  `json:"asset"`
	Date     string  `json:"date"`
	Quantity float64 `json:"quantity"`
}

type ibkrImportResult struct {
	WrittenClosings []string            `json:"writtenClosings,omitempty"`
	Conflicts       []ibkrMatchConflict `json:"conflicts,omitempty"`
	Realized        int                 `json:"realized"`
	Upgraded        int                 `json:"upgraded"`
	Pending         []ibkrPendingTrade  `json:"pending"`
	Imported        int                 `json:"imported"`
	Duplicates      int                 `json:"duplicates"`
	Skipped         int                 `json:"skipped"`
	OpenContracts   float64             `json:"openContracts"`
}

func (s *service) importIBKR(w http.ResponseWriter, r *http.Request) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "multipart/form-data" || r.Header.Get("X-IBKR-Import") != "1" {
		writeError(w, http.StatusBadRequest, "请通过导入入口上传 IBKR XML 文件")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, ibkrUploadLimit)
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "上传格式无效")
		return
	}

	var result ibkrImportResult
	var fills []ibkrFill
	seen := make(map[[2]string]ibkrExecution)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "读取上传失败，请检查文件，总大小上限为 20 MB")
			return
		}
		if part.FormName() != "files" || part.FileName() == "" {
			writeError(w, http.StatusBadRequest, "请上传一个或多个 XML 文件")
			return
		}
		data, err := io.ReadAll(part)
		if err != nil {
			writeError(w, http.StatusBadRequest, "读取文件失败，总大小上限为 20 MB")
			return
		}
		fileFills, skipped, err := parseIBKR(data, seen)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("%s：%s", part.FileName(), err))
			return
		}
		fills = append(fills, fileFills...)
		result.Skipped += skipped
	}
	if len(fills) == 0 {
		writeError(w, http.StatusBadRequest, "未找到可导入的美元期权成交明细，请检查 Flex Query 的字段和 Executions 设置")
		return
	}
	s.finishIBKRImport(w, r, fills, seen, result, nil)
}

func (s *service) finishIBKRImport(w http.ResponseWriter, r *http.Request, fills []ibkrFill, seen map[[2]string]ibkrExecution, result ibkrImportResult, syncRange *reviewRange) {
	for i := range fills {
		fills[i].source = seen[[2]string{fills[i].source.Account, fills[i].id}]
	}
	items, open, pending, err := matchIBKR(fills)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result.OpenContracts = open
	result.Pending = pending
	if err := s.saveIBKR(r, items, &result, syncRange); err != nil {
		if errors.Is(err, errIBKRConflictingMatch) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		log.Printf("import IBKR trades: %v", err)
		writeError(w, http.StatusInternalServerError, "导入保存失败，请重试")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func parseIBKR(data []byte, seen map[[2]string]ibkrExecution) ([]ibkrFill, int, error) {
	var report ibkrReport
	if err := xml.Unmarshal(data, &report); err != nil || len(report.Statements) == 0 {
		return nil, 0, errors.New("无法读取 Activity Flex Query XML 报表")
	}
	return parseIBKRExecutions(report, seen)
}

func parseIBKRExecutions(report ibkrReport, seen map[[2]string]ibkrExecution) ([]ibkrFill, int, error) {
	var fills []ibkrFill
	skipped := 0
	for _, statement := range report.Statements {
		if statement.Trades == nil {
			continue
		}
		for _, source := range statement.Trades.Rows {
			if source.Level != "EXECUTION" || source.Category != "OPT" || source.Currency != "USD" {
				skipped++
				continue
			}
			if source.Account == "" {
				source.Account = statement.Account
			}
			fill, err := parseIBKRFill(source)
			if err != nil {
				return nil, 0, fmt.Errorf("成交 %s：%w", source.ID, err)
			}
			key := [2]string{source.Account, fill.id}
			if previous, ok := seen[key]; ok {
				// Overlapping reports may differ only in whether the optional P/L field was selected.
				if source.Realized == "" {
					source.Realized = previous.Realized
				}
				if previous.Realized == "" && source.Realized != "" {
					previous.Realized = source.Realized
					seen[key] = previous
				}
				if source != previous {
					return nil, 0, fmt.Errorf("成交 %s 在不同文件中的数据不一致", source.ID)
				}
				continue
			}
			seen[key] = source
			fills = append(fills, fill)
		}
	}
	return fills, skipped, nil
}

func parseIBKRFill(source ibkrExecution) (ibkrFill, error) {
	id := source.ID
	if id == "" {
		return ibkrFill{}, errors.New("缺少 Trade ID")
	}
	brokerSettlement := false
	for _, code := range strings.Split(source.Notes, ";") {
		switch strings.TrimSpace(code) {
		case "A", "AEx", "Ex", "GEA":
			brokerSettlement = true
			fallthrough
		case "Ep":
			if source.Position != "C" {
				return ibkrFill{}, fmt.Errorf("成交代码 %s 缺少有效平仓标记", code)
			}
		case "CP", "Ca", "Co":
			return ibkrFill{}, fmt.Errorf("成交代码 %s 需要手工复核，无法自动配对", code)
		}
	}
	if source.Account == "" || source.Contract == "" ||
		(source.Action != "BUY" && source.Action != "SELL") ||
		(source.Position != "O" && source.Position != "C" && source.Position != "C;O") ||
		(source.Right != "C" && source.Right != "P") ||
		(source.CommissionCurrency != "" && source.CommissionCurrency != "USD") {
		return ibkrFill{}, errors.New("账户、合约、方向、开平仓标记、期权类型或佣金币种无效")
	}
	at, err := time.Parse("20060102;150405", source.DateTime)
	if err != nil {
		return ibkrFill{}, errors.New("Date/Time 应为 yyyyMMdd;HHmmss")
	}
	date := at.Format("2006-01-02")
	if source.TradeDate != "" {
		tradeDate, err := time.Parse("20060102", source.TradeDate)
		if err != nil {
			return ibkrFill{}, errors.New("Trade Date 应为 yyyyMMdd")
		}
		date = tradeDate.Format("2006-01-02")
	}
	expiry, err := time.Parse("20060102", source.Expiry)
	if err != nil {
		return ibkrFill{}, errors.New("Expiry 应为 yyyyMMdd")
	}
	quantity, _ := strconv.ParseFloat(source.Quantity, 64)
	price, priceErr := strconv.ParseFloat(source.Price, 64)
	strike, _ := strconv.ParseFloat(source.Strike, 64)
	multiplier, _ := strconv.ParseFloat(source.Multiplier, 64)
	commission, commissionErr := strconv.ParseFloat(source.Commission, 64)
	var taxes float64
	var taxErr error
	if source.Taxes != "" {
		taxes, taxErr = strconv.ParseFloat(source.Taxes, 64)
	}
	if priceErr != nil || commissionErr != nil || taxErr != nil ||
		!finite(commission) || !finite(taxes) || !finite(quantity) ||
		quantity == 0 || math.Abs(quantity) > 1<<53 || quantity != math.Trunc(quantity) ||
		!finite(price) || price < 0 || (source.Position != "C" && price == 0) {
		return ibkrFill{}, errors.New("张数、成交价、佣金或交易税无效")
	}
	optionType := "call"
	if source.Right == "P" {
		optionType = "put"
	}
	side := "long"
	if (source.Action == "SELL") == (source.Position == "O") {
		side = "short"
	}
	item := trade{
		Asset: source.Underlying, Market: "美股期权", OptionType: optionType,
		Side: side, Date: date, Expiration: expiry.Format("2006-01-02"),
		Strike: strike, Multiplier: multiplier, Quantity: math.Abs(quantity),
	}
	// IBKR reports charges as negative cash flows and rebates as positive cash flows.
	return ibkrFill{source: source, key: [2]string{source.Account, source.Contract},
		id: id, at: at, item: item, feePerContract: -(commission + taxes) / item.Quantity, brokerSettlement: brokerSettlement}, nil
}

func matchIBKR(fills []ibkrFill) ([]ibkrClosedTrade, float64, []ibkrPendingTrade, error) {
	sort.Slice(fills, func(i, j int) bool {
		a, b := fills[i], fills[j]
		if !a.at.Equal(b.at) {
			return a.at.Before(b.at)
		}
		// Trade IDs are normally decimal; compare by length before lexicographic order.
		if len(a.id) != len(b.id) {
			return len(a.id) < len(b.id)
		}
		return a.id < b.id
	})
	type lot struct {
		fill      ibkrFill
		remaining float64
	}
	type positionKey struct {
		contract [2]string
		side     string
	}
	positions := make(map[positionKey][]lot)
	var items []ibkrClosedTrade
	pending := make([]ibkrPendingTrade, 0)
	var openContracts float64
	for _, fill := range fills {
		key := positionKey{fill.key, fill.item.Side}
		remaining := fill.item.Quantity
		if fill.source.Position == "O" {
			positions[key] = append(positions[key], lot{fill, remaining})
			openContracts += remaining
			continue
		}
		queue := positions[key]
		var reversingOpen float64
		if fill.source.Position == "C;O" {
			var closingQuantity float64
			for _, open := range queue {
				closingQuantity += open.remaining
			}
			if closingQuantity <= 0 || closingQuantity >= remaining {
				// The execution contains both legs, but the report does not split their quantities.
				pending = append(pending, ibkrPendingTrade{fill.id, fill.item.Asset, fill.item.Date, fill.item.Quantity})
				delete(positions, key)
				openContracts -= closingQuantity
				continue
			}
			reversingOpen = remaining - closingQuantity
			remaining = closingQuantity
			fill.item.Quantity = closingQuantity
		}
		start := len(items)
		closeID := ibkrCloseKey(fill.source.Account, fill.id)
		for remaining > 0 && len(queue) > 0 {
			open := &queue[0]
			if open.fill.item.Multiplier != fill.item.Multiplier || open.fill.item.Strike != fill.item.Strike ||
				open.fill.item.Expiration != fill.item.Expiration || open.fill.item.OptionType != fill.item.OptionType {
				return nil, 0, nil, fmt.Errorf("平仓成交 %s 的合约信息与开仓不一致", fill.id)
			}
			matched := math.Min(remaining, open.remaining)
			if !fill.brokerSettlement {
				item := fill.item
				hash := sha256.Sum256([]byte(strings.Join([]string{fill.source.Account, open.fill.id, fill.id}, "\x00")))
				item.ID = fmt.Sprintf("ibkr-%x", hash)
				item.OpenDate = open.fill.item.Date
				openHash := sha256.Sum256([]byte(open.fill.source.Account + "\x00" + open.fill.id))
				item.IBKROpenID = fmt.Sprintf("%x", openHash)
				item.OpenedAt = open.fill.at.Format("2006-01-02T15:04:05")
				item.Entry, _ = strconv.ParseFloat(open.fill.source.Price, 64)
				item.Exit, _ = strconv.ParseFloat(fill.source.Price, 64)
				item.Quantity = matched
				item.Fees = (open.fill.feePerContract + fill.feePerContract) * matched
				item.Note = "IBKR 导入"
				if err := checkTrade(&item); err != nil {
					return nil, 0, nil, fmt.Errorf("平仓成交 %s：%w", fill.id, err)
				}
				items = append(items, ibkrClosedTrade{trade: item, closeID: closeID, account: fill.source.Account})
			}
			open.remaining -= matched
			remaining -= matched
			openContracts -= matched
			if open.remaining == 0 {
				queue = queue[1:]
			}
		}
		positions[key] = queue
		if reversingOpen > 0 {
			// Remaining contracts open a new position on the other side at the same price.
			fill.item.Side = "long"
			if fill.source.Action == "SELL" {
				fill.item.Side = "short"
			}
			openKey := positionKey{fill.key, fill.item.Side}
			positions[openKey] = append(positions[openKey], lot{fill, reversingOpen})
			openContracts += reversingOpen
		}
		if fill.brokerSettlement || remaining > 0 {
			// The broker P/L applies to the whole close; for exercise/assignment it may
			// transfer the option premium into the underlying rather than realizing it here.
			items = items[:start]
			pnl, err := strconv.ParseFloat(fill.source.Realized, 64)
			if err != nil || !finite(pnl) {
				pending = append(pending, ibkrPendingTrade{fill.id, fill.item.Asset, fill.item.Date, fill.item.Quantity})
				continue
			}
			item := fill.item
			item.ID = "ibkr-realized-" + closeID
			item.Exit, _ = strconv.ParseFloat(fill.source.Price, 64)
			item.IBKRRealized = &pnl
			item.Note = "IBKR 已实现盈亏 · 缺开仓明细"
			if fill.brokerSettlement {
				item.Note = "IBKR 已实现盈亏 · 行权或指派"
			}
			if err := checkTrade(&item); err != nil {
				return nil, 0, nil, fmt.Errorf("平仓成交 %s：%w", fill.id, err)
			}
			items = append(items, ibkrClosedTrade{trade: item, closeID: closeID, account: fill.source.Account})
		}
	}
	return items, openContracts, pending, nil
}

func (s *service) saveIBKR(r *http.Request, items []ibkrClosedTrade, result *ibkrImportResult, syncRange *reviewRange) error {
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeIBKRImport(ctx, tx, items, result, syncRange); err != nil {
		return err
	}
	if syncRange == nil && r.Header.Get("X-IBKR-Preview") == "1" {
		result.WrittenClosings = nil
		return tx.Rollback()
	}
	return tx.Commit()
}

func writeIBKRImport(ctx context.Context, tx *sql.Tx, items []ibkrClosedTrade, result *ibkrImportResult, syncRange *reviewRange) error {
	for start := 0; start < len(items); {
		end := start + 1
		closeID := items[start].closeID
		for end < len(items) && items[end].closeID == closeID {
			end++
		}
		group := items[start:end]
		fallback := group[0].IBKRRealized != nil
		fingerprint := "realized"
		if !fallback {
			// Keep prior fingerprints compatible when reimporting to fill opening dates.
			pairs := append([]ibkrClosedTrade(nil), group...)
			for i := range pairs {
				pairs[i].OpenDate = ""
				pairs[i].OpenedAt = ""
				pairs[i].IBKROpenID = ""
			}
			data, err := json.Marshal(pairs)
			if err != nil {
				return err
			}
			fingerprint = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO ibkr_closings VALUES (?, ?) ON CONFLICT(id) DO NOTHING", closeID, fingerprint)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_close_accounts (close_id, account)
			VALUES (?, ?) ON CONFLICT(close_id) DO NOTHING`, closeID, group[0].account); err != nil {
			return err
		}
		var stored string
		if err := tx.QueryRowContext(ctx, "SELECT fingerprint FROM ibkr_closings WHERE id = ?", closeID).Scan(&stored); err != nil {
			return err
		}
		start = end
		switch {
		case fallback && stored != "realized":
			result.Duplicates++
			continue
		case !fallback && stored == "realized":
			var note string
			err := tx.QueryRowContext(ctx, "SELECT note FROM trades WHERE id = ?", "ibkr-realized-"+closeID).Scan(&note)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM trades WHERE id = ?", "ibkr-realized-"+closeID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE ibkr_closings SET fingerprint = ? WHERE id = ?", fingerprint, closeID); err != nil {
				return err
			}
			if note != "" && note != "IBKR 已实现盈亏 · 缺开仓明细" {
				group[0].Note = note
			}
			result.Upgraded++
		case stored != fingerprint:
			if syncRange == nil {
				return errIBKRConflictingMatch
			}
			// A different report window can pair an existing close with different lots.
			// Preserve the stored close and commit other verified groups in this batch.
			conflict := ibkrMatchConflict{Asset: group[0].Asset, Date: group[0].Date}
			for _, item := range group {
				conflict.Quantity += item.Quantity
			}
			result.Conflicts = append(result.Conflicts, conflict)
			continue
		}
		wroteClosing := false
		for _, item := range group {
			item.IBKRCloseID = closeID
			saved, err := insertTrade(ctx, tx, item.trade)
			if err != nil {
				return err
			}
			count, err := saved.RowsAffected()
			if err != nil {
				return err
			}
			if count == 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE trades SET ibkr_close_id = ?
					WHERE id = ? AND ibkr_close_id = ''`, closeID, item.ID); err != nil {
					return err
				}
			}
			if count == 0 && item.OpenDate != "" {
				if _, err := tx.ExecContext(ctx, `UPDATE trades SET open_date = ?
					WHERE id = ? AND open_date = '' AND trade_date >= ?`, item.OpenDate, item.ID, item.OpenDate); err != nil {
					return err
				}
			}
			if count == 0 && item.OpenedAt != "" {
				if _, err := tx.ExecContext(ctx, `UPDATE trades SET opened_at = ?
					WHERE id = ? AND opened_at = '' AND open_date = ?`, item.OpenedAt, item.ID, item.OpenDate); err != nil {
					return err
				}
			}
			if count == 0 && item.IBKROpenID != "" {
				if _, err := tx.ExecContext(ctx, `UPDATE trades SET ibkr_open_id = ?
					WHERE id = ? AND ibkr_open_id = '' AND open_date = ?`, item.IBKROpenID, item.ID, item.OpenDate); err != nil {
					return err
				}
			}
			wroteClosing = wroteClosing || count > 0
			result.Imported += int(count)
			result.Duplicates += 1 - int(count)
			if fallback {
				result.Realized += int(count)
			}
		}
		if wroteClosing {
			result.WrittenClosings = append(result.WrittenClosings, closeID)
		}
	}
	status := ibkrSyncStatus{Range: syncRange, SyncedAt: time.Now().UTC(), Result: *result}
	payload, err := json.Marshal(status)
	if err != nil {
		return err
	}
	source := "xml"
	if syncRange != nil {
		source = "sync"
		if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_sync_status (id, payload) VALUES (1, ?)
			ON CONFLICT(id) DO UPDATE SET payload = excluded.payload`, string(payload)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_import_history (source, payload) VALUES (?, ?)`,
		source, string(payload)); err != nil {
		return err
	}
	return nil
}
