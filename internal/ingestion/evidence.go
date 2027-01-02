package ingestion

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/positions"
)

type Coverage struct {
	Kind          string           `json:"kind"`
	Account       string           `json:"account,omitempty"`
	Currency      string           `json:"currency,omitempty"`
	Configured    bool             `json:"configured"`
	Target        string           `json:"target"`
	Through       string           `json:"through,omitempty"`
	Requested     *calendar.Range  `json:"requested,omitempty"`
	Periods       []calendar.Range `json:"periods,omitempty"`
	Gaps          []calendar.Range `json:"gaps,omitempty"`
	Executions    *int             `json:"executions,omitempty"`
	OpenPositions *int             `json:"openPositions,omitempty"`
}

type CoverageReport struct {
	Accounts []AccountCurrency `json:"accounts"`
	Sources  []Coverage        `json:"sources"`
}

func flexConfigured(config FlexCredentials) bool {
	return flexDigits.MatchString(config.Token) && flexDigits.MatchString(config.QueryID)
}

func ibkrPositionTarget(target, lastSession string) string {
	day := min(target, lastSession)
	if !calendar.IsSession(day) {
		date, err := time.Parse(time.DateOnly, day)
		if err != nil {
			return ""
		}
		return calendar.PreviousSession(date).Format(time.DateOnly)
	}
	return day
}

func (s *Service) ReadIBKRCoverage(ctx context.Context, target, positionTarget string) (CoverageReport, error) {
	report := CoverageReport{Accounts: []AccountCurrency{}, Sources: []Coverage{}}
	snap := s.currentFlex(ctx)
	tradeConfig := snap.credentials("trades")
	navConfig := snap.credentials("nav")
	cashConfig := snap.credentials("cash")

	defaults := []Coverage{
		{Kind: "trades", Target: target, Configured: flexConfigured(tradeConfig)},
		{Kind: "nav", Target: ibkrPositionTarget(target, target), Configured: flexConfigured(navConfig)},
		{Kind: "cash", Target: target, Configured: flexConfigured(cashConfig)},
		{Kind: "positions", Target: positionTarget, Configured: flexConfigured(snap.credentials("positions"))},
	}
	entries := make(map[ibkrCoverageKey]Coverage)
	navStarts := make(map[AccountCurrency]string)
	accounts := make(map[AccountCurrency]bool)
	put := func(item Coverage) {
		scope := AccountCurrency{Account: item.Account, Currency: item.Currency}
		entries[ibkrCoverageKey{item.Kind, scope}] = item
		accounts[scope] = true
		accounts[AccountCurrency{Account: item.Account}] = true
	}

	archive, err := s.ReadTradeBackfill(ctx)
	if err != nil {
		return report, err
	}
	var payload string
	err = s.db.QueryRowContext(ctx, `SELECT payload FROM ibkr_sync_status WHERE id=1`).Scan(&payload)
	if err == nil {
		var previous SyncStatus
		if err := json.Unmarshal([]byte(payload), &previous); err != nil {
			return report, err
		}
		defaults[0].Requested = previous.Range
	} else if !errors.Is(err, sql.ErrNoRows) {
		return report, err
	}

	job, err := s.ReadIBKRRefresh(ctx)
	if err != nil {
		return report, err
	}
	if job != nil {
		for i := range defaults {
			for _, stage := range job.Stages {
				if stage.Kind == defaults[i].Kind && stage.From != "" {
					to := stage.RequestTo
					if to == "" {
						to = job.Target
					}
					defaults[i].Requested = &calendar.Range{From: stage.From, To: to}
				}
			}
		}
	}

	if archive != nil {
		for account, windows := range tradeArchiveCoverage(archive) {
			item := defaults[0]
			item.Account = account
			for _, window := range windows {
				item.Periods = append(item.Periods, window.Dates)
				item.Through = window.Dates.To
			}
			var count int
			last := item.Periods[len(item.Periods)-1]
			err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ibkr_trade_executions
				WHERE config_key=? AND account=? AND trade_date BETWEEN ? AND ?`, archive.ConfigKey, account, last.From, last.To).Scan(&count)
			if err != nil {
				return report, err
			}
			item.Executions = &count
			item.Gaps = CoverageGaps(item.Periods, item.Periods[0].From, target)
			put(item)
		}
	}

	for _, source := range []struct {
		index int
		query string
	}{
		{1, `SELECT account, currency, MIN(report_date), MAX(report_date), '' FROM ibkr_daily_nav GROUP BY account, currency`},
		{2, `SELECT account, currency, first_day, last_day, '' FROM ibkr_cash_flow_periods ORDER BY first_day, last_day`},
		{3, `SELECT p.account, '', p.report_date, p.report_date, p.payload FROM pmcc_position_days p
			JOIN (SELECT account, MAX(report_date) AS day FROM pmcc_position_days GROUP BY account) latest
			ON p.account=latest.account AND p.report_date=latest.day`},
	} {
		rows, err := s.db.QueryContext(ctx, source.query)
		if err != nil {
			return report, err
		}
		for rows.Next() {
			item := defaults[source.index]
			var first, raw string
			if err := rows.Scan(&item.Account, &item.Currency, &first, &item.Through, &raw); err != nil {
				rows.Close()
				return report, err
			}
			scope := AccountCurrency{Account: item.Account, Currency: item.Currency}
			switch item.Kind {
			case "nav":
				navStarts[scope] = first
			case "cash":
				previous := entries[ibkrCoverageKey{"cash", scope}]
				item.Periods = append(previous.Periods, calendar.Range{From: first, To: item.Through})
				item.Through = max(previous.Through, item.Through)
			case "positions":
				var snapshot positions.Snapshot
				if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
					rows.Close()
					return report, err
				}
				count := len(snapshot.Positions)
				item.OpenPositions = &count
			}
			put(item)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return report, err
		}
	}

	for scope := range accounts {
		report.Accounts = append(report.Accounts, scope)
	}
	slices.SortFunc(report.Accounts, func(a, b AccountCurrency) int {
		if a.Account == b.Account {
			return cmp.Compare(a.Currency, b.Currency)
		}
		return cmp.Compare(a.Account, b.Account)
	})
	for _, source := range defaults {
		report.Sources = append(report.Sources, source)
		for _, scope := range report.Accounts {
			if (source.Kind == "trades" || source.Kind == "positions") != (scope.Currency == "") {
				continue
			}
			item, ok := entries[ibkrCoverageKey{source.Kind, scope}]
			if !ok {
				item = source
				item.Account, item.Currency = scope.Account, scope.Currency
			}
			if source.Kind == "cash" {
				first := navStarts[scope]
				if len(item.Periods) > 0 && (first == "" || item.Periods[0].From < first) {
					first = item.Periods[0].From
				}
				item.Gaps = CoverageGaps(item.Periods, first, target)
			}
			report.Sources = append(report.Sources, item)
		}
	}
	return report, nil
}

type ibkrCoverageKey struct {
	kind string
	AccountCurrency
}
