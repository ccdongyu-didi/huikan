package ingestion

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ledger"
)

const UploadLimit = 20 << 20

type Execution struct {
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
			Rows []Execution `xml:"Trade"`
		} `xml:"Trades"`
	} `xml:"FlexStatements>FlexStatement"`
}

type Fill struct {
	Source           Execution
	ID               string
	At               time.Time
	Item             ledger.Trade
	FeePerContract   float64
	BrokerSettlement bool
}

type ibkrClosedTrade = ledger.Match

func CloseKey(account, id string) string { return ledger.CloseKey(account, id) }

type ibkrPendingTrade = ledger.Pending
type ImportResult = ledger.ImportResult

func ParseIBKR(data []byte, seen map[[2]string]Execution) ([]Fill, int, error) {
	var report ibkrReport
	if err := xml.Unmarshal(data, &report); err != nil || len(report.Statements) == 0 {
		return nil, 0, errors.New("无法读取 Activity Flex Query XML 报表")
	}
	return parseIBKRExecutions(report, seen)
}

func parseIBKRExecutions(report ibkrReport, seen map[[2]string]Execution) ([]Fill, int, error) {
	var fills []Fill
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
			fill, err := ParseIBKRFill(source)
			if err != nil {
				return nil, 0, fmt.Errorf("成交 %s：%w", source.ID, err)
			}
			key := [2]string{source.Account, fill.ID}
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

func ParseIBKRFill(source Execution) (Fill, error) {
	id := source.ID
	if id == "" {
		return Fill{}, errors.New("缺少 Trade ID")
	}
	brokerSettlement := false
	for _, code := range strings.Split(source.Notes, ";") {
		switch strings.TrimSpace(code) {
		case "A", "AEx", "Ex", "GEA":
			brokerSettlement = true
			fallthrough
		case "Ep":
			if source.Position != "C" {
				return Fill{}, fmt.Errorf("成交代码 %s 缺少有效平仓标记", code)
			}
		case "CP", "Ca", "Co":
			return Fill{}, fmt.Errorf("成交代码 %s 需要手工复核，无法自动配对", code)
		}
	}
	if source.Account == "" || source.Contract == "" ||
		(source.Action != "BUY" && source.Action != "SELL") ||
		(source.Position != "O" && source.Position != "C" && source.Position != "C;O") ||
		(source.Right != "C" && source.Right != "P") ||
		(source.CommissionCurrency != "" && source.CommissionCurrency != "USD") {
		return Fill{}, errors.New("账户、合约、方向、开平仓标记、期权类型或佣金币种无效")
	}
	at, err := time.Parse("20060102;150405", source.DateTime)
	if err != nil {
		return Fill{}, errors.New("Date/Time 应为 yyyyMMdd;HHmmss")
	}
	date := at.Format("2006-01-02")
	if source.TradeDate != "" {
		tradeDate, err := time.Parse("20060102", source.TradeDate)
		if err != nil {
			return Fill{}, errors.New("Trade Date 应为 yyyyMMdd")
		}
		date = tradeDate.Format("2006-01-02")
	}
	expiry, err := time.Parse("20060102", source.Expiry)
	if err != nil {
		return Fill{}, errors.New("Expiry 应为 yyyyMMdd")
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
		return Fill{}, errors.New("张数、成交价、佣金或交易税无效")
	}
	optionType := "call"
	if source.Right == "P" {
		optionType = "put"
	}
	side := "long"
	if (source.Action == "SELL") == (source.Position == "O") {
		side = "short"
	}
	item := ledger.Trade{
		Asset: source.Underlying, Market: "美股期权", OptionType: optionType,
		Side: side, Date: date, Expiration: expiry.Format("2006-01-02"),
		Strike: strike, Multiplier: multiplier, Quantity: math.Abs(quantity),
	}
	// IBKR reports charges as negative cash flows and rebates as positive cash flows.
	return Fill{Source: source,
		ID: id, At: at, Item: item, FeePerContract: -(commission + taxes) / item.Quantity, BrokerSettlement: brokerSettlement}, nil
}

func ledgerExecutions(fills []Fill) []ledger.Execution {
	executions := make([]ledger.Execution, len(fills))
	for i, f := range fills {
		executions[i] = ledger.Execution{Account: f.Source.Account, Contract: f.Source.Contract, ID: f.ID, At: f.At,
			Trade: f.Item, FeePerContract: f.FeePerContract, Settlement: f.BrokerSettlement,
			Position: f.Source.Position, Action: f.Source.Action, Price: f.Source.Price, Realized: f.Source.Realized,
		}
	}
	return executions
}

func matchIBKR(fills []Fill) ([]ibkrClosedTrade, float64, []ibkrPendingTrade, error) {
	return ledger.MatchFIFO(ledgerExecutions(fills), time.Now())
}

func (s *Service) saveIBKR(ctx context.Context, items []ibkrClosedTrade, result *ImportResult, syncRange *calendar.Range, preview bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	batch, err := s.startReview(ctx, tx, "trades")
	if err != nil {
		return err
	}
	if err := writeIBKRImport(ctx, tx, items, result, syncRange, batch); err != nil {
		return err
	}
	if err := finishReview(batch); err != nil {
		return err
	}
	if syncRange == nil && preview {
		result.WrittenClosings = nil
		return tx.Rollback()
	}
	return tx.Commit()
}

func writeIBKRImport(ctx context.Context, tx *sql.Tx, items []ibkrClosedTrade, result *ImportResult, syncRange *calendar.Range, batch *TradeChanges) error {
	if err := ledger.WriteMatches(ctx, tx, items, result, syncRange != nil, batch); err != nil {
		return err
	}

	status := SyncStatus{Range: syncRange, SyncedAt: time.Now().UTC(), Result: *result}
	payload, err := json.Marshal(status)
	if err != nil {
		return err
	}
	source := "xml"
	if syncRange != nil {
		source = "sync"
		if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_sync_status (id, payload) VALUES (1, ?)
			AS incoming ON DUPLICATE KEY UPDATE payload = incoming.payload`, string(payload)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_import_history (source, payload) VALUES (?, ?)`,
		source, string(payload)); err != nil {
		return err
	}
	return nil
}
