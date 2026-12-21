package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
)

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
type PositionDetails struct {
	Symbol     string   `json:"symbol,omitempty"`
	PutCall    string   `json:"putCall,omitempty"`
	Expiry     string   `json:"expiry,omitempty"`
	Strike     float64  `json:"strike,omitempty"`
	Cost       *float64 `json:"cost,omitempty"`
	Unrealized *float64 `json:"unrealized,omitempty"`
	Basis      *float64 `json:"basis,omitempty"`
	Value      *float64 `json:"value,omitempty"`
}

func optionalAmount(raw string) *float64 {
	v, err := cashFlowNumber(raw)
	if err != nil {
		return nil
	}
	return &v
}
func (f PositionFields) details() PositionDetails {
	d := PositionDetails{Symbol: strings.ToUpper(strings.TrimSpace(f.Symbol)), PutCall: strings.ToUpper(f.PutCall), Unrealized: optionalAmount(f.Unrealized), Value: optionalAmount(f.Value), Basis: optionalAmount(f.Basis)}
	d.Expiry, _ = flexDate(f.Expiry)
	if v := optionalAmount(f.Strike); v != nil && *v > 0 {
		d.Strike = *v
	}
	d.Cost, _ = pmccOptionalPrice(f.Cost)
	return d
}

type optionRow struct {
	ID string `json:"id"`
	pmccPosition
	DTE    *int     `json:"dte,omitempty"`
	Net    *float64 `json:"net,omitempty"`
	PnL    *float64 `json:"pnl,omitempty"`
	Source string   `json:"source,omitempty"`
	Issue  string   `json:"issue,omitempty"`
}
type positionReport struct {
	Accounts   []string    `json:"accounts"`
	Account    string      `json:"account"`
	Target     string      `json:"target"`
	Date       string      `json:"date"`
	Configured bool        `json:"configured"`
	Rows       []optionRow `json:"rows"`
}

func positionRow(id, date string, p pmccPosition, f *contractFacts) optionRow {
	r := optionRow{ID: id, pmccPosition: p}
	if f == nil {
		f = &contractFacts{}
	}
	mergeFact(&f.asset, p.Symbol, "标的", f)
	mergeFact(&f.right, p.PutCall, "类型", f)
	mergeFact(&f.strike, p.Strike, "行权价", f)
	mergeFact(&f.expiry, p.Expiry, "到期日", f)
	mergeFact(&f.multiplier, p.Multiplier, "乘数", f)
	var issues []string
	if len(f.conflicts) > 0 {
		issues = append(issues, strings.Join(f.conflicts, "、")+"冲突")
	}
	if !slices.Contains(f.conflicts, "标的") {
		r.Symbol = f.asset
	} else {
		r.Symbol = ""
	}
	if !slices.Contains(f.conflicts, "类型") && (f.right == "P" || f.right == "C") {
		r.PutCall = f.right
	} else {
		r.PutCall = ""
	}
	if !slices.Contains(f.conflicts, "行权价") && f.strike > 0 {
		r.Strike = f.strike
	} else {
		r.Strike = 0
	}
	r.Expiry = ""
	if exp, err := time.Parse(time.DateOnly, f.expiry); err == nil && !slices.Contains(f.conflicts, "到期日") {
		base, _ := time.Parse(time.DateOnly, date)
		n := int(exp.Sub(base).Hours() / 24)
		r.DTE = &n
		r.Expiry = f.expiry
		if n < 0 {
			issues = append(issues, "到期日早于报表日")
		}
	}
	if r.Symbol == "" || r.PutCall == "" || r.Strike == 0 || r.Expiry == "" {
		issues = append(issues, "合约资料待补")
	}
	units := p.Quantity * p.Multiplier
	if p.Mark == nil {
		issues = append(issues, "缺日终价")
	}
	if !slices.Contains(f.conflicts, "乘数") && units != 0 {
		if p.Mark != nil {
			net := *p.Mark * units
			if p.Value != nil && math.Abs(net-*p.Value) > 0.01+math.Abs(units)*0.000001 {
				issues = append(issues, "张数与市值待核对")
			} else if finite(net) {
				r.Net = &net
			}
		}
		if p.Basis != nil && *p.Basis/units >= 0 {
			cost := *p.Basis / units
			if r.Cost == nil {
				r.Cost = &cost
			} else if math.Abs(*r.Cost-cost) > 0.0001+0.01/math.Abs(units) {
				r.Cost = nil
				issues = append(issues, "成本口径冲突")
			}
		}
	}
	if r.Cost == nil {
		issues = append(issues, "缺单位成本")
	}
	if p.Unrealized != nil {
		r.PnL = p.Unrealized
		r.Source = "券商"
	} else if r.Cost != nil && r.Net != nil {
		v := (*p.Mark - *r.Cost) * units
		if finite(v) {
			r.PnL = &v
			r.Source = "估算"
		}
	}
	r.Issue = strings.Join(issues, " · ")
	return r
}

func (s *service) positions(ctx context.Context, account, target string) (positionReport, error) {
	_, cfgErr := loadPMCCPositionConfig()
	report := positionReport{Target: target, Configured: cfgErr == nil, Accounts: []string{}, Rows: []optionRow{}}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT account FROM pmcc_position_days WHERE report_date<=?
 UNION SELECT account FROM ibkr_daily_nav UNION SELECT account FROM ibkr_trade_executions ORDER BY account`, target)
	if err != nil {
		return report, err
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return report, err
		}
		if a != "" {
			report.Accounts = append(report.Accounts, a)
		}
	}
	if err := rows.Err(); err != nil {
		return report, err
	}
	if account != "" && !slices.Contains(report.Accounts, account) {
		return report, errPositionAccount
	}
	if account == "" && len(report.Accounts) > 0 {
		account = report.Accounts[0]
	}
	report.Account = account
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT report_date,payload FROM pmcc_position_days WHERE account=? AND report_date<=? ORDER BY report_date DESC LIMIT 1`, account, target).Scan(&report.Date, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return report, nil
	}
	if err != nil {
		return report, err
	}
	var day pmccPositionDay
	if json.Unmarshal(raw, &day) != nil || day.Account != account || day.Date != report.Date || day.Positions == nil {
		return report, errors.New("持仓快照无效")
	}
	facts, err := readContractFacts(ctx, tx, day)
	if err != nil {
		return report, err
	}
	for id, p := range day.Positions {
		if p.Quantity != 0 {
			report.Rows = append(report.Rows, positionRow(id, day.Date, p, facts[id]))
		}
	}
	return report, tx.Commit()
}

var errPositionAccount = errors.New("无权查看此账户")

func (s *service) handlePositions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	report, err := s.positions(r.Context(), r.URL.Query().Get("account"), pmccTargetDate())
	if errors.Is(err, errPositionAccount) {
		writeError(w, 403, err.Error())
		return
	}
	if err != nil {
		writeError(w, 500, "读取日终持仓失败，请重试")
		return
	}
	writeJSON(w, 200, report)
}
