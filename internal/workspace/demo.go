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
	"huikan/internal/risk"
)

func SeedDemo(db *sql.DB) error {
	return seed(db, calendar.CompletedSession(time.Now()), false)
}

// Only the public sample rolls forward. Member demos retain their original
// dates, preferences, budget and conversations.
func seed(db *sql.DB, date string, guest bool) error {
	latest, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return err
	}
	version := int64(1)
	if guest {
		version = latest.Unix()
	}
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("INSERT INTO demo_seed VALUES(?) ON DUPLICATE KEY UPDATE version=version", version)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if guest {
		if err = clearPreviousGuest(ctx, tx, version); err != nil {
			return err
		}
		if err = risk.SetFloor(ctx, tx, "DEMO", "50000", false); err != nil {
			return err
		}
	}
	if err = seedDemo(ctx, tx, latest); err != nil {
		return err
	}
	return tx.Commit()
}

func clearPreviousGuest(ctx context.Context, tx *sql.Tx, version int64) error {
	prior, err := tx.ExecContext(ctx, "DELETE FROM demo_seed WHERE version > 1 AND version < ?", version)
	if err != nil {
		return err
	}
	if n, err := prior.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if err := ledger.ClearGuestSample(ctx, tx); err != nil {
		return err
	}
	if err := account.ClearGuestSample(ctx, tx); err != nil {
		return err
	}
	return positions.ClearGuestSample(ctx, tx)
}

var demoNotes = map[string]string{
	"sample-01": "原本想等到收盘。\n价格一跳，我就提前卖掉了。",
	"sample-02": "到了计划里的退出价。\n这次没有再等反弹。",
	"sample-03": "进场时记下的理由，到第二天已经不成立了。",
	"sample-04": "开仓前写好了退出条件，盘中没有改。",
	"sample-05": "平仓前又看了一遍计划。\n这笔只做一个交易日。",
	"sample-06": "原本只想平一半，最后把两张都买了回来。",
	"sample-07": "下单时只看了方向，忽略了剩余时间。",
	"sample-08": "触及目标后平仓，没有再加一张。",
	"sample-09": "这次没有跟着第一根阳线进场。",
	"sample-10": "收盘时按原计划买回。下次也把退出时间写清楚。",
	"sample-11": "第一次触发止损时犹豫了。",
	"sample-12": "先确定最多能承受多少，再决定张数。",
}

// LegacyDemoNote supplies a display note for pre-journal samples without
// re-seeding a workspace or overwriting the original batch remark.
func LegacyDemoNote(item ledger.Trade) *string {
	if item.Note != "模拟交易 · 仅供练习" || item.ID != item.IBKRCloseID {
		return nil
	}
	note, ok := demoNotes[item.ID]
	if !ok {
		return nil
	}
	return &note
}

func seedDemo(ctx context.Context, tx *sql.Tx, latest time.Time) error {
	// Dates follow completed US sessions. All prices and balances are fictional.
	day := latest
	for i, exit := range []float64{3.6, 3.2, 0.8, 1.4, 4.1, 2.7, 1.2, 0.6, 3.1, 1.8, 1.4, 3.9} {
		j := i % 4
		id := fmt.Sprintf("sample-%02d", i+1)
		item := ledger.Trade{ID: id, Asset: []string{"SPY", "QQQ", "AAPL", "MSFT"}[j],
			Market: "美股期权", OptionType: []string{"call", "put", "put", "call"}[j], Side: []string{"long", "short", "long", "short"}[j],
			Date: day.Format(time.DateOnly), OpenDate: calendar.PreviousSession(day).Format(time.DateOnly),
			Strike: []float64{650, 580, 250, 480}[j], Expiration: day.AddDate(0, 0, 21).Format(time.DateOnly),
			Entry: 2.5, Exit: exit, Quantity: float64(1 + i%2), Multiplier: 100, Fees: 1.5, Note: demoNotes[id]}
		item.IBKRCloseID = item.ID
		if err := ledger.InsertCloseAccount(ctx, tx, item.ID, "DEMO"); err != nil {
			return err
		}
		if _, err := ledger.Insert(ctx, tx, item); err != nil {
			return err
		}
		day = calendar.PreviousSession(calendar.PreviousSession(day))
	}
	day = latest
	for _, nav := range []float64{50510, 50380, 50660, 50560, 50820, 50920, 50840, 50910, 50700, 50580, 50420, 50300, 50400, 50200, 49980, 49730, 49800, 49550, 49860, 49900, 50020, 50240, 50180, 50000} {
		if err := account.InsertNAV(ctx, tx, "DEMO", day.Format(time.DateOnly), "USD", nav, "demo"); err != nil {
			return err
		}
		day = calendar.PreviousSession(day)
	}
	date := latest.Format(time.DateOnly)
	if err := account.InsertCashFlowPeriod(ctx, tx, "DEMO", "USD", day.Format(time.DateOnly), date); err != nil {
		return err
	}
	mark, cost := 3.2, 2.6
	snapshot := positions.Snapshot{Account: "DEMO", Date: date, Positions: map[string]positions.Position{
		"101": {PositionDetails: positions.PositionDetails{Symbol: "SPY", PutCall: "C", Expiry: latest.AddDate(0, 0, 45).Format(time.DateOnly), Strike: 650, Cost: &cost}, Quantity: 2, Multiplier: 100, Mark: &mark},
	}}
	return positions.SaveSnapshots(ctx, tx, []positions.Snapshot{snapshot})
}
