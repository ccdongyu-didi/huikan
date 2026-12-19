package workbench

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math"
	"net/http"
	"sort"
	"time"

	"huikan/internal/leaps"
)

const (
	riskSPYShock      = .05
	riskExpiryDays    = 7
	riskScenarioRate  = .04
	riskScenarioYield = .01
)

type riskAccount struct {
	ID       string `json:"id"`
	Currency string `json:"currency"`
	NAVDate  string `json:"navDate"`
}

type riskAlert struct {
	StrategyID int64    `json:"strategyId"`
	Strategy   string   `json:"strategy"`
	HoldingID  string   `json:"holdingId,omitempty"`
	Contract   string   `json:"contract,omitempty"`
	Reasons    []string `json:"reasons"`
	priority   int
}

type riskStressRow struct {
	ID     int64    `json:"id"`
	Name   string   `json:"name"`
	Asset  string   `json:"asset,omitempty"`
	Change *float64 `json:"change,omitempty"`
	Reason string   `json:"reason,omitempty"`
}

type riskStress struct {
	Shock     float64         `json:"shock"`
	Spot      *float64        `json:"spot,omitempty"`
	Source    string          `json:"source,omitempty"`
	Change    *float64        `json:"change,omitempty"`
	NAVShare  *float64        `json:"navShare,omitempty"`
	Covered   int             `json:"covered"` // Fully modeled USD option contracts in the broker snapshot.
	Contracts *int            `json:"contracts,omitempty"`
	Rows      []riskStressRow `json:"rows"`
}

type riskReport struct {
	Accounts     []riskAccount       `json:"accounts"`
	Account      *riskAccount        `json:"account,omitempty"`
	TargetDate   string              `json:"targetDate"`
	SnapshotDate string              `json:"snapshotDate"`
	Adjusted     []ibkrAdjustedPoint `json:"adjusted"`
	Alerts       []riskAlert         `json:"alerts"`
	Stress       riskStress          `json:"stress"`
	ExDate       string              `json:"exDate"`
}

type riskStrategy struct {
	pmccStrategy
	Asset, Account string
	pmccStatus
}

func readRiskAccounts(ctx context.Context, tx *sql.Tx) ([]riskAccount, error) {
	rows, err := tx.QueryContext(ctx, `SELECT account, currency, MAX(report_date)
		FROM ibkr_daily_nav GROUP BY account, currency ORDER BY MAX(report_date) DESC, account, currency`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	accounts := make([]riskAccount, 0)
	for rows.Next() {
		var account riskAccount
		if err := rows.Scan(&account.ID, &account.Currency, &account.NAVDate); err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

func riskStrategies(strategies []pmccStrategy, legs []pmccLeg, snapshots map[string]pmccPositionDay, target string) ([]riskStrategy, map[string]pmccLeg) {
	byID := make(map[string]pmccLeg, len(legs))
	for _, leg := range legs {
		byID[leg.ID] = leg
	}
	statuses := pmccStatuses(strategies, legs, snapshots, target)
	result := make([]riskStrategy, 0, len(strategies))
	for _, strategy := range strategies {
		for _, id := range strategy.Legs {
			if leg, ok := byID[id]; ok {
				result = append(result, riskStrategy{strategy, leg.Asset, leg.Account, statuses[strategy.ID]})
				break
			}
		}
	}
	return result, byID
}

func riskAlerts(strategies []riskStrategy, target, exDate string, spySpot *float64) []riskAlert {
	alerts := make([]riskAlert, 0)
	for _, strategy := range strategies {
		if strategy.RealizedPartial || (strategy.State == "待核对" && len(strategy.Holdings) == 0) {
			reasons := strategy.Review
			if len(reasons) == 0 {
				reasons = []string{"策略持仓或结算待核对"}
			}
			alerts = append(alerts, riskAlert{StrategyID: strategy.ID, Strategy: strategy.Name, Reasons: reasons, priority: 0})
		}
		for _, holding := range strategy.Holdings {
			side := "长腿"
			if holding.Side == "short" {
				side = "短腿"
			}
			alert := riskAlert{StrategyID: strategy.ID, Strategy: strategy.Name, HoldingID: holding.ID, priority: 3,
				Contract: fmt.Sprintf("%s %s %g Call · %s %g 张", strategy.Asset, holding.Expiration, holding.Strike, side, holding.Quantity)}
			if holding.Unrealized == nil && holding.Status != "" {
				alert.Reasons = append(alert.Reasons, holding.Status)
				alert.priority = 0
			}
			if holding.Side == "short" && holding.Days > 0 && holding.Multiplier == 100 && holding.Quantity-holding.Covered > 1e-7 {
				alert.Reasons = append(alert.Reasons, fmt.Sprintf("%g 张未覆盖", holding.Quantity-holding.Covered))
				alert.priority = 0
			}
			if holding.Days > 0 && holding.Days <= riskExpiryDays {
				alert.Reasons = append(alert.Reasons, fmt.Sprintf("距到期 %d 个自然日", holding.Days))
				alert.priority = min(alert.priority, 1)
			}
			if strategy.Asset == "SPY" && holding.Side == "short" && holding.Days > 0 {
				if spySpot != nil && *spySpot > holding.Strike {
					alert.Reasons = append(alert.Reasons, fmt.Sprintf("实值 · SPY 收盘 $%.2f", *spySpot))
					alert.priority = min(alert.priority, 1)
				}
				if exDate >= target && exDate <= holding.Expiration {
					alert.Reasons = append(alert.Reasons, "持仓跨手填 SPY 除息日 "+exDate)
					if pmccDays(target, exDate) <= riskExpiryDays {
						alert.priority = min(alert.priority, 1)
					}
				}
			}
			if len(alert.Reasons) > 0 {
				alerts = append(alerts, alert)
			}
		}
	}
	sort.SliceStable(alerts, func(i, j int) bool { return alerts[i].priority < alerts[j].priority })
	return alerts
}

func buildRiskStress(strategies []riskStrategy, legs map[string]pmccLeg, snapshot pmccPositionDay, target, source string, spot *float64) riskStress {
	stress := riskStress{Shock: -riskSPYShock, Spot: spot, Source: source, Rows: make([]riskStressRow, 0)}
	if snapshot.Date == target {
		n := len(snapshot.Positions)
		stress.Contracts = &n
	}
	modeled := make(map[string]float64)
	var total float64
	hasModel := false
	for _, strategy := range strategies {
		if len(strategy.Holdings) == 0 && !strategy.RealizedPartial && strategy.State != "待核对" {
			continue
		}
		row := riskStressRow{ID: strategy.ID, Name: strategy.Name, Asset: strategy.Asset}
		position := pmccScenarioPosition{pmccStatus: strategy.pmccStatus, Asset: strategy.Asset}
		available := pmccScenarioPositionsAvailable(position, target)
		switch {
		case strategy.Asset != "SPY":
			row.Reason = "标的未纳入 SPY 压力测试"
		case available != nil:
			row.Reason = available.Error()
		case spot == nil:
			row.Reason = "缺少同日 SPY 收盘价"
		default:
			points, err := calculatePMCCScenario(*spot, *spot*riskSPYShock, riskScenarioRate, riskScenarioYield, true, position)
			if err != nil {
				row.Reason = err.Error()
				break
			}
			change := points[0].Change
			row.Change, hasModel = &change, true
			total += change
			for _, holding := range strategy.Holdings {
				contract := legs[holding.ID].contract
				if holding.Side == "short" {
					modeled[contract] -= holding.Quantity
				} else {
					modeled[contract] += holding.Quantity
				}
			}
		}
		stress.Rows = append(stress.Rows, row)
	}
	if hasModel {
		stress.Change = &total
	}
	for contract, quantity := range modeled {
		if position, ok := snapshot.Positions[contract]; ok && math.Abs(position.Quantity-quantity) < 1e-7 {
			stress.Covered++
		}
	}
	sort.SliceStable(stress.Rows, func(i, j int) bool {
		a, b := stress.Rows[i].Change, stress.Rows[j].Change
		return a != nil && (b == nil || *a < *b)
	})
	return stress
}

func (s *service) handleRisk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	query := r.URL.Query()
	target := pmccTargetDate()
	exDate := query.Get("exDate")
	if exDate != "" && (!leaps.ValidRange(exDate, exDate) || !leaps.IsSession(exDate)) {
		writeError(w, http.StatusBadRequest, "除息日须是有效的美股交易日")
		return
	}
	if exDate < target {
		exDate = ""
	}

	report, err := s.loadRisk(r, target, exDate)
	if err != nil {
		log.Printf("read risk workspace: %v", err)
		writeError(w, http.StatusInternalServerError, "暂时无法读取风险数据")
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *service) loadRisk(r *http.Request, target, exDate string) (riskReport, error) {
	ctx := r.Context()
	report := riskReport{TargetDate: target, ExDate: exDate, Alerts: []riskAlert{}, Stress: riskStress{Shock: -riskSPYShock, Rows: []riskStressRow{}}}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	accounts, err := readRiskAccounts(ctx, tx)
	if err != nil {
		return report, err
	}
	strategies, err := readPMCCStrategies(ctx, tx)
	if err != nil {
		return report, err
	}
	legs, err := readPMCCLegs(ctx, tx, flexTradeKey(loadFlexCredentials()))
	if err != nil {
		return report, err
	}
	snapshots, err := readPMCCPositionDays(ctx, tx, target)
	if err != nil {
		return report, err
	}
	positions, byID := riskStrategies(strategies, legs, snapshots, target)
	known := make(map[string]bool)
	for _, account := range accounts {
		known[account.ID] = true
	}
	for _, item := range positions {
		if !known[item.Account] {
			accounts = append(accounts, riskAccount{ID: item.Account, Currency: "USD"})
			known[item.Account] = true
		}
	}
	var snapshotOnly []string
	for id := range snapshots {
		if !known[id] {
			snapshotOnly = append(snapshotOnly, id)
		}
	}
	sort.Strings(snapshotOnly)
	for _, id := range snapshotOnly {
		accounts = append(accounts, riskAccount{ID: id, Currency: "USD"})
	}
	report.Accounts = accounts
	if len(accounts) == 0 {
		return report, nil
	}
	report.Account = &accounts[0]
	for i := range accounts {
		if accounts[i].ID == r.URL.Query().Get("account") && accounts[i].Currency == r.URL.Query().Get("currency") {
			report.Account = &accounts[i]
			break
		}
	}
	account := report.Account
	snapshot := snapshots[account.ID]
	report.SnapshotDate = snapshot.Date
	var nav float64
	if account.Currency == "USD" && account.NAVDate == target {
		if err := tx.QueryRowContext(ctx, `SELECT nav FROM ibkr_daily_nav WHERE account=? AND currency=? AND report_date=?`,
			account.ID, account.Currency, target).Scan(&nav); err != nil {
			return report, err
		}
	}
	if err := tx.Commit(); err != nil {
		return report, err
	}
	report.Adjusted, err = s.readIBKRAdjustedNAV(ctx, account.ID, account.Currency)
	if err != nil {
		return report, err
	}

	selected := make([]riskStrategy, 0, len(positions))
	needsSpot := false
	for _, position := range positions {
		if position.Account == account.ID {
			selected = append(selected, position)
			needsSpot = needsSpot || (position.Asset == "SPY" && len(position.Holdings) > 0)
		}
	}
	var spot *float64
	var source string
	if needsSpot {
		quoteCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		price, name, quoteErr := s.pmccScenarioSpot(r.WithContext(quoteCtx), "SPY", target)
		cancel()
		if quoteErr == nil {
			spot, source = &price, name
		}
	}
	report.Alerts = riskAlerts(selected, target, exDate, spot)
	report.Stress = buildRiskStress(selected, byID, snapshot, target, source, spot)
	if report.Stress.Change != nil && nav > 0 {
		share := *report.Stress.Change / nav
		report.Stress.NAVShare = &share
	}
	return report, nil
}
