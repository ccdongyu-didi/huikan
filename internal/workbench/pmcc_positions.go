package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"huikan/internal/leaps"
)

const pmccPositionSchema = `
CREATE TABLE IF NOT EXISTS pmcc_position_days (
	account TEXT NOT NULL,
	report_date TEXT NOT NULL,
	payload TEXT NOT NULL,
	PRIMARY KEY (account, report_date)
);
CREATE TABLE IF NOT EXISTS pmcc_settlements (
	id TEXT PRIMARY KEY NOT NULL,
	payload TEXT NOT NULL
);`

type pmccPosition struct {
	PositionDetails
	Quantity   float64  `json:"quantity"`
	Multiplier float64  `json:"multiplier"`
	Mark       *float64 `json:"mark,omitempty"`
}

type pmccPositionDay struct {
	Account   string                  `json:"account"`
	Date      string                  `json:"date"`
	Positions map[string]pmccPosition `json:"positions"`
}

type pmccSettlement struct {
	ID        string
	Account   string
	Contract  string
	Date      string
	Side      string
	Kind      string
	Quantity  float64
	Price     *float64
	Fees      float64
	FeesKnown bool
	Clock     pmccClock
}

type pmccPositionXML struct {
	PositionFields
	Account    string `xml:"accountId,attr"`
	Currency   string `xml:"currency,attr"`
	Category   string `xml:"assetCategory,attr"`
	Level      string `xml:"levelOfDetail,attr"`
	Contract   string `xml:"conid,attr"`
	ReportDate string `xml:"reportDate,attr"`
	Quantity   string `xml:"position,attr"`
	Side       string `xml:"side,attr"`
	Multiplier string `xml:"multiplier,attr"`
	Mark       string `xml:"markPrice,attr"`
}

type pmccSettlementXML struct {
	Account  string `xml:"accountId,attr"`
	Currency string `xml:"currency,attr"`
	Category string `xml:"assetCategory,attr"`
	Right    string `xml:"putCall,attr"`
	Contract string `xml:"conid,attr"`
	Date     string `xml:"date,attr"`
	Type     string `xml:"transactionType,attr"`
	ID       string `xml:"tradeID,attr"`
	Quantity string `xml:"quantity,attr"`
	Price    string `xml:"tradePrice,attr"`
	Fees     string `xml:"commisionsAndTax,attr"`
	AltFees  string `xml:"commissionsAndTax,attr"`
}

func parsePMCCFlex(report []byte, dates reviewRange, latest string) ([]pmccPositionDay, []pmccSettlement, error) {
	var document struct {
		XMLName    xml.Name `xml:"FlexQueryResponse"`
		Statements []struct {
			Account   string `xml:"accountId,attr"`
			From      string `xml:"fromDate,attr"`
			To        string `xml:"toDate,attr"`
			Positions *struct {
				Rows []pmccPositionXML `xml:"OpenPosition"`
			} `xml:"OpenPositions"`
			Settlements []pmccSettlementXML `xml:"OptionEAE>OptionEAE"`
		} `xml:"FlexStatements>FlexStatement"`
	}
	if err := xml.Unmarshal(report, &document); err != nil || len(document.Statements) == 0 {
		return nil, nil, errors.New("无法读取 IBKR Activity Flex XML")
	}

	var snapshots []pmccPositionDay
	var settlements []pmccSettlement
	seenDays := make(map[[2]string]bool)
	seenEvents := make(map[string]bool)
	for _, statement := range document.Statements {
		if statement.Positions == nil && len(statement.Settlements) == 0 {
			continue
		}
		day, err := flexDate(statement.To)
		if err != nil || day > latest || statement.Account == "" ||
			(dates.To != "" && (day > dates.To || day < dates.From)) {
			return nil, nil, errors.New("持仓报表缺少账户或有效结算日期，请核对 Flex Query 区间")
		}
		if statement.Positions != nil {
			key := [2]string{statement.Account, day}
			if seenDays[key] {
				return nil, nil, errors.New("同一账户和日期重复，请导出账户级汇总")
			}
			seenDays[key] = true
			snapshot := pmccPositionDay{Account: statement.Account, Date: day, Positions: make(map[string]pmccPosition)}
			for _, row := range statement.Positions.Rows {
				if row.Category == "" || row.Currency == "" {
					return nil, nil, errors.New("持仓行缺少 Asset Class 或 Currency")
				}
				if row.Category != "OPT" || row.Currency != "USD" {
					continue
				}
				if row.Account != "" && row.Account != statement.Account {
					return nil, nil, errors.New("持仓行与报表账户不一致")
				}
				rowDate, dateErr := flexDate(row.ReportDate)
				if rowDate != day || dateErr != nil || row.Contract == "" || !strings.EqualFold(row.Level, "SUMMARY") {
					return nil, nil, errors.New("持仓需使用 Open Positions 的账户级 Summary 与报表截至日")
				}
				if _, duplicate := snapshot.Positions[row.Contract]; duplicate {
					return nil, nil, errors.New("同一合约重复，请使用账户级 Summary")
				}
				position, err := parsePMCCPosition(row)
				if err != nil {
					return nil, nil, err
				}
				snapshot.Positions[row.Contract] = position
			}
			snapshots = append(snapshots, snapshot)
		}

		for _, row := range statement.Settlements {
			if row.Category != "OPT" || row.Currency != "USD" || row.Right == "P" {
				continue
			}
			from, fromErr := flexDate(statement.From)
			date, err := flexDate(row.Date)
			if err != nil || fromErr != nil || row.Right != "C" || date < from || date > day ||
				(row.Account != "" && row.Account != statement.Account) || row.ID == "" || row.Contract == "" {
				return nil, nil, errors.New("结算记录缺少日期、Call 标记、交易 ID 或合约编号")
			}
			event, err := parsePMCCSettlement(row, statement.Account, date)
			if err != nil {
				return nil, nil, err
			}
			if seenEvents[event.ID] {
				return nil, nil, errors.New("报表有重复的期权结算交易 ID")
			}
			seenEvents[event.ID] = true
			settlements = append(settlements, event)
		}
	}
	if len(snapshots)+len(settlements) == 0 {
		return nil, nil, errors.New("报表没有 Open Positions 或可用的期权结算，请核对 Flex Query")
	}
	return snapshots, settlements, nil
}

func parsePMCCPosition(row pmccPositionXML) (pmccPosition, error) {
	quantity, quantityErr := cashFlowNumber(row.Quantity)
	multiplier, multiplierErr := cashFlowNumber(row.Multiplier)
	if quantityErr != nil || multiplierErr != nil || quantity != math.Trunc(quantity) ||
		math.Abs(quantity) > 1<<53 || multiplier <= 0 || multiplier > 100000 {
		return pmccPosition{}, errors.New("持仓张数或合约乘数无效")
	}
	switch strings.ToUpper(strings.TrimSpace(row.Side)) {
	case "LONG":
		if quantity < 0 {
			return pmccPosition{}, errors.New("持仓张数与多头方向不一致")
		}
	case "SHORT":
		quantity = -math.Abs(quantity)
	default:
		return pmccPosition{}, errors.New("报表缺少持仓方向 Side")
	}
	mark, err := pmccOptionalPrice(row.Mark)
	if err != nil {
		return pmccPosition{}, err
	}
	return pmccPosition{PositionDetails: row.details(), Quantity: quantity, Multiplier: multiplier, Mark: mark}, nil
}

func pmccOptionalPrice(raw string) (*float64, error) {
	if raw == "" || raw == "-" || strings.EqualFold(raw, "N/A") {
		return nil, nil
	}
	value, err := cashFlowNumber(raw)
	if err != nil || value < 0 || value > 1e9 {
		return nil, errors.New("报表期权报价无效")
	}
	return &value, nil
}

func parsePMCCSettlement(row pmccSettlementXML, account, date string) (pmccSettlement, error) {
	event := pmccSettlement{
		ID: ibkrCloseKey(account, row.ID), Account: account, Contract: row.Contract, Date: date,
		Clock: pmccClock{Date: date, ID: row.ID},
	}
	switch strings.ToLower(strings.TrimSpace(row.Type)) {
	case "assignment", "assign":
		event.Side, event.Kind = "short", "assignment"
	case "exercise":
		event.Side, event.Kind = "long", "exercise"
	case "expiration", "expiry", "expire":
		event.Kind = "expiration"
	default:
		return pmccSettlement{}, errors.New("无法识别报表期权结算类型")
	}
	quantity, err := cashFlowNumber(row.Quantity)
	if err != nil || quantity == 0 || quantity != math.Trunc(quantity) || math.Abs(quantity) > 1<<53 {
		return pmccSettlement{}, errors.New("报表期权结算张数无效")
	}
	event.Quantity = math.Abs(quantity)
	event.Price, err = pmccOptionalPrice(row.Price)
	if err != nil {
		return pmccSettlement{}, err
	}
	rawFee := row.Fees
	if rawFee == "" {
		rawFee = row.AltFees
	}
	if rawFee != "" {
		amount, err := cashFlowNumber(rawFee)
		if err != nil || math.Abs(amount) > 1e9 {
			return pmccSettlement{}, errors.New("报表期权结算费用无效")
		}
		event.Fees, event.FeesKnown = -amount, true
	}
	return event, nil
}

func readPMCCPositionDays(ctx context.Context, tx *sql.Tx, latest string) (map[string]pmccPositionDay, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM pmcc_position_days AS p
		WHERE report_date = (SELECT MAX(report_date) FROM pmcc_position_days
			WHERE account = p.account AND report_date <= ?)`, latest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]pmccPositionDay)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var day pmccPositionDay
		if err := json.Unmarshal(raw, &day); err != nil {
			return nil, err
		}
		result[day.Account] = day
	}
	return result, rows.Err()
}

func readPMCCSettlements(ctx context.Context, tx *sql.Tx) ([]pmccSettlement, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM pmcc_settlements`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []pmccSettlement
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var event pmccSettlement
		if err := json.Unmarshal(raw, &event); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func (s *service) savePMCCFlex(ctx context.Context, snapshots []pmccPositionDay, events []pmccSettlement) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, snapshot := range snapshots {
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pmcc_position_days(account, report_date, payload)
			VALUES (?, ?, ?) ON CONFLICT (account, report_date) DO UPDATE SET payload = excluded.payload`,
			snapshot.Account, snapshot.Date, raw); err != nil {
			return err
		}
	}
	for _, event := range events {
		raw, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pmcc_settlements(id, payload) VALUES (?, ?)
			ON CONFLICT (id) DO UPDATE SET payload = excluded.payload`, event.ID, raw); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func parsePMCCPositionQueryID(raw json.RawMessage) (string, error) {
	id := strings.TrimSpace(string(raw))
	if id == "" || id == "null" {
		return "", errors.New("缺少持仓报表 ID，请在本地配置 positionsQueryId")
	}
	if id[0] == '"' {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return "", errors.New("positionsQueryId 格式无效")
		}
		id = strings.TrimSpace(value)
	}
	switch id {
	case "":
		return "", errors.New("缺少持仓报表 ID，请在本地配置 positionsQueryId")
	case "你的持仓报表QueryID":
		return "", errors.New("positionsQueryId 仍是示例文字，请替换为 IBKR 持仓报表的数字 Query ID")
	}
	if !flexDigits.MatchString(id) {
		return "", errors.New("positionsQueryId 必须填写 IBKR 持仓报表的数字 Query ID")
	}
	return id, nil
}

func loadPMCCPositionConfig() (flexCredentials, error) {
	var local struct {
		QueryID json.RawMessage `json:"positionsQueryId"`
	}
	if content, err := os.ReadFile("data/ibkr-flex.json"); err == nil {
		if err := json.Unmarshal(content, &local); err != nil {
			return flexCredentials{}, errors.New("无法读取本地 ibkr-flex.json，请检查 JSON 格式")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return flexCredentials{}, errors.New("无法读取本地 ibkr-flex.json，请检查文件权限")
	}
	if override := os.Getenv("IBKR_FLEX_POSITIONS_QUERY_ID"); override != "" {
		local.QueryID, _ = json.Marshal(override)
	}
	id, err := parsePMCCPositionQueryID(local.QueryID)
	if err != nil {
		return flexCredentials{}, err
	}
	config := loadFlexCredentials()
	if !flexDigits.MatchString(config.Token) {
		return flexCredentials{}, errors.New("缺少有效的 IBKR Flex Token，请检查本地配置")
	}
	config.QueryID = id
	return config, nil
}

type pmccPositionSyncResult struct {
	Snapshots   int    `json:"snapshots"`
	Settlements int    `json:"settlements"`
	Date        string `json:"date,omitempty"`
	Target      string `json:"target,omitempty"`
}

func pmccPreviousSession(date time.Time) time.Time {
	for day := date.AddDate(0, 0, -1); ; day = day.AddDate(0, 0, -1) {
		if leaps.IsSession(day.Format(time.DateOnly)) {
			return day
		}
	}
}

func (s *service) fetchPMCCPositions(ctx context.Context, config flexCredentials, dates reviewRange, previousIfUnavailable bool, fetch flexReportFetcher) (pmccPositionSyncResult, error) {
	from, _ := time.Parse(time.DateOnly, dates.From)
	to, _ := time.Parse(time.DateOnly, dates.To)
	target := dates.To
	report, err := fetch(ctx, config, from, to)
	if previousIfUnavailable && errors.Is(err, errFlexUnavailable) {
		previous := pmccPreviousSession(to)
		dates = reviewRange{From: previous.Format(time.DateOnly), To: previous.Format(time.DateOnly)}
		report, err = fetch(ctx, config, previous, previous)
	}
	if err != nil {
		if errors.Is(err, errFlexUnavailable) {
			return pmccPositionSyncResult{}, errors.New("IBKR 尚未提供请求交易日的持仓报表（错误码 1003），可稍后重试或上传 XML")
		}
		return pmccPositionSyncResult{}, err
	}
	snapshots, events, err := parsePMCCFlex(report, dates, target)
	if err != nil {
		return pmccPositionSyncResult{}, err
	}
	if len(snapshots) == 0 {
		return pmccPositionSyncResult{}, errors.New("同步报表缺少 Open Positions，请在 IBKR 报表中勾选持仓汇总 Summary")
	}
	if err := s.savePMCCFlex(ctx, snapshots, events); err != nil {
		log.Printf("save PMCC positions: %v", err)
		return pmccPositionSyncResult{}, errPMCCPositionSave
	}
	date := snapshots[0].Date
	for _, snapshot := range snapshots[1:] {
		date = min(date, snapshot.Date)
	}
	return pmccPositionSyncResult{Snapshots: len(snapshots), Settlements: len(events), Date: date, Target: target}, nil
}

var errPMCCPositionSave = errors.New("持仓或结算保存失败")

func (s *service) syncPMCCPositions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if r.Header.Get("X-IBKR-Import") != "1" {
		writeError(w, http.StatusBadRequest, "请通过 PMCC 工作台同步持仓")
		return
	}
	config, configErr := loadPMCCPositionConfig()
	if configErr != nil {
		writeError(w, http.StatusServiceUnavailable, configErr.Error())
		return
	}
	latest := pmccTargetDate()
	defaultRange := reviewRange{From: latest, To: latest}
	dates, err := decodeFlexSyncRange(w, r, defaultRange)
	if err != nil || dates.To > latest {
		writeError(w, http.StatusBadRequest, "请选择有效且已收盘的持仓报表日期")
		return
	}
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(60 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		writeError(w, http.StatusInternalServerError, "无法启动 IBKR 持仓同步")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	result, err := s.fetchPMCCPositions(ctx, config, dates, dates == defaultRange, downloadIncrementalFlexReport)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errPMCCPositionSave) {
			status = http.StatusInternalServerError
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *service) refreshPMCCPositionStage(ctx context.Context, target string, stage *ibkrRefreshStage, fetch flexReportFetcher) error {
	config, err := loadPMCCPositionConfig()
	if err != nil {
		return err
	}
	day, err := time.Parse(time.DateOnly, min(target, pmccTargetDate()))
	if err != nil {
		return errors.New("持仓同步目标日期无效")
	}
	if !leaps.IsSession(day.Format(time.DateOnly)) {
		day = pmccPreviousSession(day)
	}
	stage.From = day.Format(time.DateOnly)
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	result, err := s.fetchPMCCPositions(ctx, config, reviewRange{From: stage.From, To: stage.From}, true, fetch)
	if err != nil {
		return err
	}
	stage.Count, stage.Through = result.Snapshots, result.Date
	if result.Date < result.Target {
		return fmt.Errorf("IBKR 尚未发布 %s 的快照，已保存 %s 的持仓", result.Target, result.Date)
	}
	return nil
}

func (s *service) importPMCCPositions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if r.Header.Get("X-PMCC") != "1" {
		writeError(w, http.StatusBadRequest, "请通过 PMCC 工作台上传")
		return
	}
	report, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ibkrUploadLimit))
	if err != nil {
		writeError(w, http.StatusBadRequest, "无法读取报表或文件超过 20 MiB")
		return
	}
	snapshots, events, err := parsePMCCFlex(report, reviewRange{}, pmccTargetDate())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.savePMCCFlex(r.Context(), snapshots, events); err != nil {
		log.Printf("save PMCC positions: %v", err)
		writeError(w, http.StatusInternalServerError, "持仓或结算保存失败")
		return
	}
	writeJSON(w, http.StatusOK, pmccPositionSyncResult{Snapshots: len(snapshots), Settlements: len(events)})
}
