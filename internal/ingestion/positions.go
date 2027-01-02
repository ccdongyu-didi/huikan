package ingestion

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/positions"
)

type positionXML struct {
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

func ParsePositionReport(report []byte, dates calendar.Range, latest string) ([]positions.Snapshot, []Settlement, error) {
	var document struct {
		XMLName    xml.Name `xml:"FlexQueryResponse"`
		Statements []struct {
			Account   string `xml:"accountId,attr"`
			From      string `xml:"fromDate,attr"`
			To        string `xml:"toDate,attr"`
			Positions *struct {
				Rows []positionXML `xml:"OpenPosition"`
			} `xml:"OpenPositions"`
			Settlements []settlementXML `xml:"OptionEAE>OptionEAE"`
		} `xml:"FlexStatements>FlexStatement"`
	}
	if err := xml.Unmarshal(report, &document); err != nil || len(document.Statements) == 0 {
		return nil, nil, errors.New("无法读取 IBKR Activity Flex XML")
	}

	var snapshots []positions.Snapshot
	var settlements []Settlement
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
			snapshot := positions.Snapshot{Account: statement.Account, Date: day, Positions: make(map[string]positions.Position)}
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
				position, err := parsePosition(row)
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
			event, err := parseSettlement(row, statement.Account, date)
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

func parsePosition(row positionXML) (positions.Position, error) {
	quantity, quantityErr := CashFlowNumber(row.Quantity)
	multiplier, multiplierErr := CashFlowNumber(row.Multiplier)
	if quantityErr != nil || multiplierErr != nil || quantity != math.Trunc(quantity) ||
		math.Abs(quantity) > 1<<53 || multiplier <= 0 || multiplier > 100000 {
		return positions.Position{}, errors.New("持仓张数或合约乘数无效")
	}
	switch strings.ToUpper(strings.TrimSpace(row.Side)) {
	case "LONG":
		if quantity < 0 {
			return positions.Position{}, errors.New("持仓张数与多头方向不一致")
		}
	case "SHORT":
		quantity = -math.Abs(quantity)
	default:
		return positions.Position{}, errors.New("报表缺少持仓方向 Side")
	}
	mark, err := optionalPositionPrice(row.Mark)
	if err != nil {
		return positions.Position{}, err
	}
	return positions.Position{PositionDetails: row.details(), Quantity: quantity, Multiplier: multiplier, Mark: mark}, nil
}

func optionalPositionPrice(raw string) (*float64, error) {
	if raw == "" || raw == "-" || strings.EqualFold(raw, "N/A") {
		return nil, nil
	}
	value, err := CashFlowNumber(raw)
	if err != nil || value < 0 || value > 1e9 {
		return nil, errors.New("报表期权报价无效")
	}
	return &value, nil
}

func (s *Service) SavePositionReport(ctx context.Context, snapshots []positions.Snapshot, events []Settlement) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changes, err := s.startReview(ctx, tx, "positions")
	if err != nil {
		return err
	}
	if err := writePositionReport(ctx, tx, snapshots, events); err != nil {
		return err
	}
	if err := finishReview(changes); err != nil {
		return err
	}
	return tx.Commit()
}
func writePositionReport(ctx context.Context, tx *sql.Tx, snapshots []positions.Snapshot, events []Settlement) error {
	if err := positions.SaveSnapshots(ctx, tx, snapshots); err != nil {
		return err
	}
	for _, event := range events {
		raw, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pmcc_settlements(id, payload) VALUES (?, ?)
			AS incoming ON DUPLICATE KEY UPDATE payload = incoming.payload`, event.ID, raw); err != nil {
			return err
		}
	}
	return nil
}

func ParsePositionQueryID(raw json.RawMessage) (string, error) {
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

type PositionSyncResult struct {
	Snapshots   int            `json:"snapshots"`
	Settlements int            `json:"settlements"`
	Date        string         `json:"date,omitempty"`
	Target      string         `json:"target,omitempty"`
	Receipts    []ScopeReceipt `json:"receipts,omitempty"`
}

func (s *Service) FetchPositions(ctx context.Context, config FlexCredentials, dates calendar.Range, previousIfUnavailable bool, fetch FlexReportFetcher) (PositionSyncResult, error) {
	fetch = s.fetcher(fetch, true)
	batch, err := downloadPositions(ctx, config, dates, previousIfUnavailable, fetch)
	if err != nil {
		return PositionSyncResult{}, err
	}
	if err = s.commitDirect(ctx, "positions", positionProof(batch), func(tx *sql.Tx, _ *TradeChanges) error {
		return writePositionReport(ctx, tx, batch.snapshots, batch.events)
	}); err != nil {
		log.Printf("save PMCC positions: %v", err)
		return PositionSyncResult{}, errPositionSave
	}
	return batch.result, nil
}

type positionBatch struct {
	snapshots []positions.Snapshot
	events    []Settlement
	result    PositionSyncResult
}

func downloadPositions(ctx context.Context, config FlexCredentials, dates calendar.Range, previousIfUnavailable bool, fetch FlexReportFetcher) (positionBatch, error) {
	from, _ := time.Parse(time.DateOnly, dates.From)
	to, _ := time.Parse(time.DateOnly, dates.To)
	target := dates.To
	report, err := fetch(ctx, config, from, to)
	if previousIfUnavailable && errors.Is(err, ErrFlexUnavailable) {
		previous := calendar.PreviousSession(to)
		dates = calendar.Range{From: previous.Format(time.DateOnly), To: previous.Format(time.DateOnly)}
		report, err = fetch(ctx, config, previous, previous)
	}
	if err != nil {
		if errors.Is(err, ErrFlexUnavailable) {
			return positionBatch{}, errors.New("IBKR 尚未提供请求交易日的持仓报表（错误码 1003），可稍后重试或上传 XML")
		}
		return positionBatch{}, err
	}
	snapshots, events, err := ParsePositionReport(report, dates, target)
	if err != nil {
		return positionBatch{}, err
	}
	if len(snapshots) == 0 {
		return positionBatch{}, errors.New("同步报表缺少 Open Positions，请在 IBKR 报表中勾选持仓汇总 Summary")
	}
	date := snapshots[0].Date
	receipts := make([]ScopeReceipt, 0, len(snapshots))
	for _, snapshot := range snapshots {
		date = min(date, snapshot.Date)
		receipts = append(receipts, ScopeReceipt{AccountCurrency{Account: snapshot.Account}, snapshot.Date})
	}
	result := PositionSyncResult{Snapshots: len(snapshots), Settlements: len(events), Date: date, Target: target, Receipts: receipts}
	return positionBatch{snapshots, events, result}, nil
}

var errPositionSave = errors.New("持仓或结算保存失败")

func (s *Service) refreshPositionStage(ctx context.Context, job *Refresh, stage *RefreshStage, config FlexCredentials, fetch FlexReportFetcher) error {
	if stage.BatchThrough == stage.RequestTo && stage.BatchThrough != "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	batch, err := downloadPositions(ctx, config, calendar.Range{From: stage.From, To: stage.From}, true, fetch)
	if err != nil {
		return err
	}
	result := batch.result
	scope := make(map[AccountCurrency]string)
	for _, receipt := range result.Receipts {
		scope[receipt.AccountCurrency] = receipt.Through
	}
	proof := positionProof(batch)
	for _, key := range proof.Subjects {
		if _, ok := scope[key]; !ok {
			scope[key] = ""
		}
	}
	if !sameAccounts(stage.Receipts, scope) {
		return errFlexScope
	}
	if err = s.commitRefreshBatch(ctx, job, stage, proof, func(tx *sql.Tx, _ *TradeChanges) error {
		if err := writePositionReport(ctx, tx, batch.snapshots, batch.events); err != nil {
			return err
		}
		stage.Count, stage.Through, stage.Receipts = result.Snapshots, result.Date, result.Receipts
		if result.Date == result.Target {
			stage.BatchThrough = result.Target
		}
		return nil
	}); err != nil {
		return err
	}
	if result.Date < result.Target {
		return fmt.Errorf("IBKR 尚未发布 %s 的快照，已保存 %s 的持仓", result.Target, result.Date)
	}
	return nil
}

// Optional Summary fields. Older snapshots only have quantity, multiplier and mark.
type PositionFields struct {
	Symbol     string `xml:"underlyingSymbol,attr"`
	PutCall    string `xml:"putCall,attr"`
	Expiry     string `xml:"expiry,attr"`
	Strike     string `xml:"strike,attr"`
	Cost       string `xml:"costBasisPrice,attr"`
	Basis      string `xml:"costBasisMoney,attr"`
	Unrealized string `xml:"fifoPnlUnrealized,attr"`
	Value      string `xml:"positionValue,attr"`
}
type PositionDetails = positions.PositionDetails

func OptionalAmount(raw string) *float64 {
	v, err := CashFlowNumber(raw)
	if err != nil {
		return nil
	}
	return &v
}
func (f PositionFields) details() PositionDetails {
	d := PositionDetails{Symbol: strings.ToUpper(strings.TrimSpace(f.Symbol)), PutCall: strings.ToUpper(f.PutCall), Unrealized: OptionalAmount(f.Unrealized), Value: OptionalAmount(f.Value), Basis: OptionalAmount(f.Basis)}
	d.Expiry, _ = flexDate(f.Expiry)
	if v := OptionalAmount(f.Strike); v != nil && *v > 0 {
		d.Strike = *v
	}
	d.Cost, _ = optionalPositionPrice(f.Cost)
	return d
}
