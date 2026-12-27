package ingestion

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	accounts "huikan/internal/account"
	"huikan/internal/calendar"
)

type AccountCurrency = accounts.AccountCurrency
type CashFlowDay = accounts.CashFlowDay
type CashFlowPeriod = accounts.CashFlowPeriod

type ibkrCashFlowXML struct {
	Account  string `xml:"accountId,attr"`
	Model    string `xml:"model,attr"`
	Type     string `xml:"type,attr"`
	ID       string `xml:"transactionID,attr"`
	Level    string `xml:"levelOfDetail,attr"`
	Date     string `xml:"reportDate,attr"`
	Time     string `xml:"dateTime,attr"`
	Amount   string `xml:"amount,attr"`
	Rate     string `xml:"fxRateToBase,attr"`
	Currency string `xml:"currency,attr"`
}

func flexDate(raw string) (string, error) {
	for _, layout := range []string{time.DateOnly, "20060102"} {
		if date, err := time.Parse(layout, raw); err == nil {
			return date.Format(time.DateOnly), nil
		}
	}
	return "", errors.New("资金报表日期无效，请使用 yyyyMMdd 或 yyyy-MM-dd")
}

func CashFlowNumber(raw string) (float64, error) {
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, errors.New("资金报表金额或汇率无效")
	}
	return value, nil
}

func isIBKRCashFunding(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "deposits & withdrawals", "deposits/withdrawals", "deposits and withdrawals",
		"deposit", "withdrawal", "deposits", "withdrawals", "internal cash transfer", "internal cash transfers", "broker transfers":
		return true
	default:
		return false
	}
}

func ParseIBKRCashFlow(report []byte, requested calendar.Range, fallbackCurrency string) ([]CashFlowPeriod, error) {
	var doc struct {
		XMLName    xml.Name `xml:"FlexQueryResponse"`
		Statements []struct {
			Account string `xml:"accountId,attr"`
			Start   string `xml:"fromDate,attr"`
			End     string `xml:"toDate,attr"`
			Summary []struct {
				Account        string `xml:"accountId,attr"`
				Model          string `xml:"model,attr"`
				Currency       string `xml:"currency,attr"`
				Start          string `xml:"fromDate,attr"`
				End            string `xml:"toDate,attr"`
				Net            string `xml:"depositsWithdrawals,attr"`
				Internal       string `xml:"internalCashTransfers,attr"`
				Position       string `xml:"positionTransfers,attr"`
				AssetTransfers string `xml:"assetTransfers,attr"`
			} `xml:"ChangeInNAV"`
			Cash *struct {
				Rows []ibkrCashFlowXML `xml:"CashTransaction"`
			} `xml:"CashTransactions"`
			Transfers []struct {
				Asset string `xml:"assetCategory,attr"`
			} `xml:"Transfers>Transfer"`
		} `xml:"FlexStatements>FlexStatement"`
	}
	if err := xml.Unmarshal(report, &doc); err != nil {
		return nil, errors.New("无法读取 IBKR 资金流水 XML")
	}
	periods := make([]CashFlowPeriod, 0)
	seenAccounts := make(map[AccountCurrency]bool)
	hasSummary, hasAccountSummary := false, false
	for _, statement := range doc.Statements {
		for _, transfer := range statement.Transfers {
			if transfer.Asset != "CASH" {
				return nil, errors.New("报表含证券转仓，当前无法准确计算该区间的现金调整盈亏")
			}
		}
		for _, summary := range statement.Summary {
			hasSummary = true
			if summary.Model != "" {
				continue
			}
			hasAccountSummary = true
			account := summary.Account
			if account == "" {
				account = statement.Account
			}
			currency := summary.Currency
			if currency == "" {
				currency = fallbackCurrency
			}
			key := AccountCurrency{Account: account, Currency: currency}
			if account == "" || !accounts.ValidCurrency(currency) || seenAccounts[key] {
				return nil, errors.New("资金报表的账户或基础币种缺失或重复，请使用账户级报表")
			}
			start, end := summary.Start, summary.End
			if start == "" {
				start = statement.Start
			}
			if end == "" {
				end = statement.End
			}
			first, firstErr := flexDate(start)
			last, lastErr := flexDate(end)
			if firstErr != nil || lastErr != nil || first > last {
				return nil, errors.New("无法核对资金报表的实际覆盖区间")
			}
			net, err := CashFlowNumber(summary.Net)
			if err != nil {
				return nil, errors.New("请在 Change in NAV 中选择 Deposits/Withdrawals")
			}
			if summary.Internal != "" {
				internal, err := CashFlowNumber(summary.Internal)
				if err != nil {
					return nil, err
				}
				net += internal
			}
			for _, amount := range []string{summary.Position, summary.AssetTransfers} {
				if amount == "" {
					continue
				}
				position, err := CashFlowNumber(amount)
				if err != nil || position != 0 {
					return nil, errors.New("报表含资产划转，当前无法准确计算该区间的现金调整盈亏")
				}
			}
			if statement.Cash == nil {
				return nil, errors.New("资金报表缺少 Cash Transactions 明细，无法确认资金流")
			}
			days, err := reconcileIBKRCashFlow(statement.Cash.Rows, key, calendar.Range{From: first, To: last}, net)
			if err != nil {
				return nil, err
			}
			covered := calendar.Range{From: max(first, requested.From), To: min(last, requested.To)}
			if covered.From > covered.To {
				continue
			}
			period := CashFlowPeriod{AccountCurrency: key, Range: covered}
			for _, day := range days {
				if day.Date >= covered.From && day.Date <= covered.To {
					period.Days = append(period.Days, day)
				}
			}
			seenAccounts[key] = true
			periods = append(periods, period)
		}
	}
	if !hasSummary {
		return nil, errors.New("资金报表缺少 Change in NAV（净资产值变动）。请编辑 cashFlowQueryId 对应的 Flex Query，添加该区块并勾选 Deposits/Withdrawals")
	}
	if !hasAccountSummary {
		return nil, errors.New("Change in NAV 只有投资模型数据，请在 Flex Query 中选择账户级汇总")
	}
	if len(periods) == 0 {
		return nil, errors.New("Change in NAV 的报表日期与所选区间不重叠，请核对 Flex Query 日期设置")
	}
	return periods, nil
}

func reconcileIBKRCashFlow(rows []ibkrCashFlowXML, key AccountCurrency, period calendar.Range, net float64) (map[string]CashFlowDay, error) {
	days := make(map[string]CashFlowDay)
	seen := make(map[string]ibkrCashFlowXML)
	var detailNet float64
	for _, row := range rows {
		if row.Model != "" || !isIBKRCashFunding(row.Type) || (row.Account != "" && row.Account != key.Account) {
			continue
		}
		if strings.EqualFold(row.Level, "SUMMARY") {
			continue
		}
		dateValue := row.Date
		if dateValue == "" {
			dateValue, _, _ = strings.Cut(row.Time, ";")
			dateValue, _, _ = strings.Cut(dateValue, "T")
			dateValue, _, _ = strings.Cut(dateValue, " ")
		}
		date, err := flexDate(dateValue)
		if err != nil {
			return nil, err
		}
		if date < period.From || date > period.To {
			continue
		}
		if row.ID != "" {
			if previous, exists := seen[row.ID]; exists {
				if row != previous {
					return nil, errors.New("资金流水含同一编号的不同记录，请检查报表明细")
				}
				continue
			}
			seen[row.ID] = row
		}
		amount, err := CashFlowNumber(row.Amount)
		if err != nil {
			return nil, err
		}
		if !accounts.ValidCurrency(row.Currency) {
			return nil, errors.New("资金流水缺少币种")
		}
		if row.Currency != key.Currency {
			rate, err := CashFlowNumber(row.Rate)
			if err != nil || rate <= 0 {
				return nil, errors.New("非基础币种资金流水缺少有效的 FX Rate to Base")
			}
			amount *= rate
			if math.IsInf(amount, 0) {
				return nil, errors.New("资金折算金额无效")
			}
		}
		detailNet += amount
		day := days[date]
		day.Date = date
		day.Deposits += max(amount, 0)
		day.Withdrawals += max(-amount, 0)
		days[date] = day
	}
	if math.IsNaN(detailNet-net) || math.Abs(detailNet-net) > 0.02 {
		return nil, errors.New("资金流水与 Change in NAV 净额不一致，请检查是否遗漏出入金、划转或币种换算")
	}
	return days, nil
}

func loadCashFlowConfig() (FlexCredentials, string) {
	var settings struct {
		QueryID string `json:"cashFlowQueryId"`
	}
	if data, err := os.ReadFile("data/ibkr-flex.json"); err == nil {
		_ = json.Unmarshal(data, &settings)
	}
	if query := os.Getenv("IBKR_FLEX_CASH_FLOW_QUERY_ID"); query != "" {
		settings.QueryID = query
	}
	config, currency := loadNAVConfig()
	config.QueryID = strings.TrimSpace(settings.QueryID)
	return config, currency
}
