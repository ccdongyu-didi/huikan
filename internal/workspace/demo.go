package workspace

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"huikan/internal/account"
	"huikan/internal/calendar"
	"huikan/internal/ledger"
	"huikan/internal/positions"
)

func SeedDemo(db *sql.DB) error {
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = seedDemo(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func seedDemo(ctx context.Context, tx *sql.Tx) error {
	result, err := tx.Exec("INSERT INTO demo_seed VALUES(1) ON DUPLICATE KEY UPDATE version=version")
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	latest, err := time.Parse(time.DateOnly, calendar.CompletedSession(time.Now()))
	if err != nil {
		return err
	}
	// Dates follow completed US sessions. All prices and balances are fictional.
	day := latest
	for i, exit := range []float64{3.6, 3.2, 0.8, 1.4, 4.1, 2.7, 1.2, 0.6, 3.1, 1.8, 1.4, 3.9} {
		j := i % 4
		item := ledger.Trade{ID: fmt.Sprintf("sample-%02d", i+1), Asset: []string{"SPY", "QQQ", "AAPL", "MSFT"}[j],
			Market: "美股期权", OptionType: []string{"call", "put", "put", "call"}[j], Side: []string{"long", "short", "long", "short"}[j],
			Date: day.Format(time.DateOnly), OpenDate: calendar.PreviousSession(day).Format(time.DateOnly),
			Strike: []float64{650, 580, 250, 480}[j], Expiration: day.AddDate(0, 0, 21).Format(time.DateOnly),
			Entry: 2.5, Exit: exit, Quantity: float64(1 + i%2), Multiplier: 100, Fees: 1.5, Note: "模拟交易 · 仅供练习"}
		item.IBKRCloseID = item.ID
		if err = ledger.InsertCloseAccount(ctx, tx, item.ID, "DEMO"); err != nil {
			return err
		}
		if _, err = ledger.Insert(ctx, tx, item); err != nil {
			return err
		}
		day = calendar.PreviousSession(calendar.PreviousSession(day))
	}
	day = latest
	for _, nav := range []float64{50510, 50380, 50660, 50560, 50820, 50920, 50840, 50910, 50700, 50580, 50420, 50300, 50400, 50200, 49980, 49730, 49800, 49550, 49860, 49900, 50020, 50240, 50180, 50000} {
		if err = account.InsertNAV(ctx, tx, "DEMO", day.Format(time.DateOnly), "USD", nav, "demo"); err != nil {
			return err
		}
		day = calendar.PreviousSession(day)
	}
	date := latest.Format(time.DateOnly)
	if err = account.InsertCashFlowPeriod(ctx, tx, "DEMO", "USD", day.Format(time.DateOnly), date); err != nil {
		return err
	}
	mark, cost := 3.2, 2.6
	snapshot := positions.Snapshot{Account: "DEMO", Date: date, Positions: map[string]positions.Position{
		"101": {PositionDetails: positions.PositionDetails{Symbol: "SPY", PutCall: "C", Expiry: latest.AddDate(0, 0, 45).Format(time.DateOnly), Strike: 650, Cost: &cost}, Quantity: 2, Multiplier: 100, Mark: &mark},
	}}
	return positions.SaveSnapshots(ctx, tx, []positions.Snapshot{snapshot})
}
