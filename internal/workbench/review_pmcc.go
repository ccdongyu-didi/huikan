package workbench

import (
	"context"
	"math"
	"net/http"
	"sort"
	"time"
)

// The review assistant evaluates assigned PMCC legs only. The risk page uses accountStress.
const riskSPYShock = .05

type reviewRiskReport struct {
	Account                  *riskAccount
	TargetDate, SnapshotDate string
	Stress                   riskStress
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

type riskStrategy struct {
	pmccStrategy
	Asset, Account string
	pmccStatus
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

func (s *service) loadReviewRisk(r *http.Request, target string) (reviewRiskReport, error) {
	ctx := r.Context()
	report := reviewRiskReport{TargetDate: target}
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
	report.Account = selectRiskAccount(r, accounts)
	if report.Account == nil {
		return report, nil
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
	report.Stress = buildRiskStress(selected, byID, snapshot, target, source, spot)
	if report.Stress.Change != nil && nav > 0 {
		share := *report.Stress.Change / nav
		report.Stress.NAVShare = &share
	}
	return report, nil
}
