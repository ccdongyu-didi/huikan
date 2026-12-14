package workbench

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"log"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const ibkrCashFlowSchema = `
CREATE TABLE IF NOT EXISTS ibkr_cash_flow_periods (
	account TEXT NOT NULL, currency TEXT NOT NULL, first_day TEXT NOT NULL, last_day TEXT NOT NULL,
	PRIMARY KEY (account, currency, first_day, last_day)
);
CREATE TABLE IF NOT EXISTS ibkr_cash_flow_days (
	account TEXT NOT NULL, currency TEXT NOT NULL, report_date TEXT NOT NULL,
	deposits REAL NOT NULL, withdrawals REAL NOT NULL,
	PRIMARY KEY (account, currency, report_date)
);`

type ibkrAccountCurrency struct {
	Account  string `json:"account"`
	Currency string `json:"currency"`
}

type ibkrCashFlowDay struct {
	Date        string
	Deposits    float64
	Withdrawals float64
}

type ibkrCashFlowPeriod struct {
	ibkrAccountCurrency
	Range reviewRange
	Days  []ibkrCashFlowDay
}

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

func cashFlowNumber(raw string) (float64, error) {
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

func parseIBKRCashFlow(report []byte, requested reviewRange, fallbackCurrency string) ([]ibkrCashFlowPeriod, error) {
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
	periods := make([]ibkrCashFlowPeriod, 0)
	accounts := make(map[ibkrAccountCurrency]bool)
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
			key := ibkrAccountCurrency{Account: account, Currency: currency}
			if account == "" || !navCurrencyCode.MatchString(currency) || accounts[key] {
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
			net, err := cashFlowNumber(summary.Net)
			if err != nil {
				return nil, errors.New("请在 Change in NAV 中选择 Deposits/Withdrawals")
			}
			if summary.Internal != "" {
				internal, err := cashFlowNumber(summary.Internal)
				if err != nil {
					return nil, err
				}
				net += internal
			}
			for _, amount := range []string{summary.Position, summary.AssetTransfers} {
				if amount == "" {
					continue
				}
				position, err := cashFlowNumber(amount)
				if err != nil || position != 0 {
					return nil, errors.New("报表含资产划转，当前无法准确计算该区间的现金调整盈亏")
				}
			}
			if statement.Cash == nil {
				return nil, errors.New("资金报表缺少 Cash Transactions 明细，无法确认资金流")
			}
			days, err := reconcileIBKRCashFlow(statement.Cash.Rows, key, reviewRange{From: first, To: last}, net)
			if err != nil {
				return nil, err
			}
			covered := reviewRange{From: max(first, requested.From), To: min(last, requested.To)}
			if covered.From > covered.To {
				continue
			}
			period := ibkrCashFlowPeriod{ibkrAccountCurrency: key, Range: covered}
			for _, day := range days {
				if day.Date >= covered.From && day.Date <= covered.To {
					period.Days = append(period.Days, day)
				}
			}
			accounts[key] = true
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

func reconcileIBKRCashFlow(rows []ibkrCashFlowXML, key ibkrAccountCurrency, period reviewRange, net float64) (map[string]ibkrCashFlowDay, error) {
	days := make(map[string]ibkrCashFlowDay)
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
		amount, err := cashFlowNumber(row.Amount)
		if err != nil {
			return nil, err
		}
		if !navCurrencyCode.MatchString(row.Currency) {
			return nil, errors.New("资金流水缺少币种")
		}
		if row.Currency != key.Currency {
			rate, err := cashFlowNumber(row.Rate)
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

func loadCashFlowConfig() (flexCredentials, string) {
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

func (s *service) syncIBKRCashFlow(w http.ResponseWriter, r *http.Request) {
	config, currency := loadCashFlowConfig()
	s.withFlexReport(w, r, config, "请先配置 IBKR cashFlowQueryId，见 README", func(w http.ResponseWriter, r *http.Request, report []byte, dates reviewRange) {
		periods, err := parseIBKRCashFlow(report, dates, currency)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		days, err := s.saveIBKRCashFlow(r.Context(), periods)
		if err != nil {
			log.Printf("save IBKR cash flow: %v", err)
			writeError(w, http.StatusInternalServerError, "资金流水保存失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"days": days, "periods": len(periods)})
	})
}

func (s *service) saveIBKRCashFlow(ctx context.Context, periods []ibkrCashFlowPeriod) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	days := 0
	for _, period := range periods {
		if _, err := tx.ExecContext(ctx, `DELETE FROM ibkr_cash_flow_days
			WHERE account=? AND currency=? AND report_date BETWEEN ? AND ?`,
			period.Account, period.Currency, period.Range.From, period.Range.To); err != nil {
			return 0, err
		}
		for _, day := range period.Days {
			if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_cash_flow_days VALUES (?, ?, ?, ?, ?)`,
				period.Account, period.Currency, day.Date, day.Deposits, day.Withdrawals); err != nil {
				return 0, err
			}
			days++
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO ibkr_cash_flow_periods VALUES (?, ?, ?, ?)`,
			period.Account, period.Currency, period.Range.From, period.Range.To); err != nil {
			return 0, err
		}
	}
	return days, tx.Commit()
}

type ibkrAdjustedPoint struct {
	ibkrNAVPoint
	Deposits    float64 `json:"deposits"`
	Withdrawals float64 `json:"withdrawals"`
	Profit      float64 `json:"profit"`
	Principal   float64 `json:"principal"`
	Baseline    string  `json:"baseline"`
}

func adjustedIBKRNAV(nav []ibkrNAVPoint, cash []ibkrCashFlowDay, periods []reviewRange) []ibkrAdjustedPoint {
	merged := make([]reviewRange, 0, len(periods))
	for _, period := range periods {
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			end, _ := time.Parse(time.DateOnly, last.To)
			if period.From <= end.AddDate(0, 0, 1).Format(time.DateOnly) {
				last.To = max(last.To, period.To)
				continue
			}
		}
		merged = append(merged, period)
	}
	for i := len(merged) - 1; i >= 0; i-- {
		period := merged[i]
		result := make([]ibkrAdjustedPoint, 0)
		var base ibkrNAVPoint
		var deposits, withdrawals float64
		flowIndex := 0
		for _, point := range nav {
			if point.Date < period.From || point.Date > period.To {
				continue
			}
			if len(result) == 0 {
				base = point
			}
			for flowIndex < len(cash) && cash[flowIndex].Date <= point.Date {
				flow := cash[flowIndex]
				if flow.Date > base.Date {
					deposits += flow.Deposits
					withdrawals += flow.Withdrawals
				}
				flowIndex++
			}
			principal := base.NAV + deposits - withdrawals
			result = append(result, ibkrAdjustedPoint{
				ibkrNAVPoint: point, Deposits: deposits, Withdrawals: withdrawals,
				Principal: principal, Profit: point.NAV - principal, Baseline: base.Date,
			})
		}
		if len(result) >= 2 {
			return result
		}
	}
	return nil
}

func (s *service) getIBKRAdjustedNAV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	account, currency := r.URL.Query().Get("account"), r.URL.Query().Get("currency")
	if account == "" || !navCurrencyCode.MatchString(currency) {
		writeError(w, http.StatusBadRequest, "请选择账户和基础币种")
		return
	}
	points, err := s.readIBKRAdjustedNAV(r.Context(), account, currency)
	if err != nil {
		log.Printf("read IBKR adjusted NAV: %v", err)
		writeError(w, http.StatusInternalServerError, "无法读取扣除出入金后的累计盈亏")
		return
	}
	writeJSON(w, http.StatusOK, points)
}

func (s *service) readIBKRAdjustedNAV(ctx context.Context, account, currency string) ([]ibkrAdjustedPoint, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	nav := make([]ibkrNAVPoint, 0)
	cash := make([]ibkrCashFlowDay, 0)
	periods := make([]reviewRange, 0)
	for _, read := range []struct {
		query string
		scan  func(func(...any) error) error
	}{
		{`SELECT report_date, nav FROM ibkr_daily_nav WHERE account=? AND currency=? ORDER BY report_date`, func(scan func(...any) error) error {
			point := ibkrNAVPoint{Account: account, Currency: currency}
			if err := scan(&point.Date, &point.NAV); err != nil {
				return err
			}
			nav = append(nav, point)
			return nil
		}},
		{`SELECT report_date, deposits, withdrawals FROM ibkr_cash_flow_days WHERE account=? AND currency=? ORDER BY report_date`, func(scan func(...any) error) error {
			var day ibkrCashFlowDay
			if err := scan(&day.Date, &day.Deposits, &day.Withdrawals); err != nil {
				return err
			}
			cash = append(cash, day)
			return nil
		}},
		{`SELECT first_day, last_day FROM ibkr_cash_flow_periods WHERE account=? AND currency=? ORDER BY first_day`, func(scan func(...any) error) error {
			var period reviewRange
			if err := scan(&period.From, &period.To); err != nil {
				return err
			}
			periods = append(periods, period)
			return nil
		}},
	} {
		rows, err := tx.QueryContext(ctx, read.query, account, currency)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			if err := read.scan(rows.Scan); err != nil {
				rows.Close()
				return nil, err
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return adjustedIBKRNAV(nav, cash, periods), nil
}
