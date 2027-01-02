package market

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"regexp"
	"sort"
	"time"

	"huikan/internal/calendar"
)

// Store is scoped to the selected workspace. Only public feeds share a client.
type Store struct {
	DB       *sql.DB
	Client   *Client
	ReadOnly bool
}

var symbolPattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9.-]{0,14}$`)

func ValidSymbol(symbol string) bool { return symbolPattern.MatchString(symbol) }

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// CloseResult distinguishes a usable observation with a persistence warning
// from a missing session and a failed read (which must stop historical search).
type CloseResult struct {
	Price                       float64
	Source, Reason, Persistence string
	Stale                       bool
}

const selectClose = "SELECT close,source FROM market_closes WHERE symbol=? AND session=?"

var errCloseReadback = errors.New("cannot verify stored close")

func readClose(row *sql.Row) (CloseResult, error) {
	v := CloseResult{Persistence: "stored"}
	if err := row.Scan(&v.Price, &v.Source); err != nil {
		return CloseResult{}, err
	}
	if !finite(v.Price) || v.Price <= 0 || v.Source == "" {
		return CloseResult{}, errCloseReadback
	}
	return v, nil
}

func (s Store) SessionClose(ctx, network context.Context, symbol, date string) (float64, string, error) {
	v, err := s.LookupClose(ctx, network, symbol, date, s.Client.Now())
	return v.Price, v.Source, err
}

// LookupClose uses the frozen business time across all historical candidates.
func (s Store) LookupClose(ctx, network context.Context, symbol, date string, now time.Time) (CloseResult, error) {
	end, dateErr := time.Parse(time.DateOnly, date)
	if !ValidSymbol(symbol) || dateErr != nil || !calendar.IsSession(date) || date > calendar.CompletedSession(now) {
		return CloseResult{Reason: "invalid_session"}, errors.New("请核对标的与已收盘的持仓快照日期")
	}
	readFailure := func() (CloseResult, error) {
		log.Printf("market use=valuation date=%s status=read_failed", date)
		return CloseResult{Reason: "read_failed"}, errors.New("本地行情读取异常，无法核实同日收盘价")
	}
	key := Range{symbol, end.AddDate(0, -1, 0).Format(time.DateOnly), date}
	if symbol == "SPY" {
		var local sql.NullFloat64
		err := s.DB.QueryRowContext(ctx, "SELECT close FROM leaps_daily WHERE date = ?", date).Scan(&local)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return readFailure()
		}
		if local.Valid && finite(local.Float64) && local.Float64 > 0 {
			return CloseResult{Price: local.Float64, Source: "本地 CSV", Persistence: "local"}, nil
		}
		if recent := RecentSPY(now); recent.To == date {
			key = recent
		}
	}
	stored, err := readClose(s.DB.QueryRowContext(ctx, selectClose, symbol, date))
	if err == nil {
		return stored, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return readFailure()
	}
	if network.Err() != nil {
		return CloseResult{Reason: "timeout"}, fmt.Errorf("缺少 %s 的 %s 收盘价（网络时限已到）", date, symbol)
	}
	r := s.Client.resolve(network, valuation, key, []string{date}, now)
	if ctx.Err() != nil {
		return CloseResult{}, ctx.Err()
	}
	if errors.Is(network.Err(), context.Canceled) {
		return CloseResult{}, network.Err()
	}
	v := CloseResult{Persistence: "none"}
	if len(r.Candles) > 0 {
		v.Price, v.Source, v.Stale = r.Candles[0].Close, r.Source, r.Stale
	}
	if !s.ReadOnly && len(r.save) > 0 {
		saved, err := s.saveCloses(ctx, key, r.save)
		if errors.Is(err, errCloseReadback) {
			return readFailure()
		} else if err != nil {
			v.Persistence = "failed"
		} else if saved.Price > 0 {
			v = saved
		}
	}
	log.Printf("market use=valuation date=%s persistence=%s", date, v.Persistence)
	if v.Price == 0 {
		v.Reason = r.Coverage.Gaps[0].Reason
		return v, r.missingPrice(symbol, date)
	}
	return v, nil
}

// Only observations verified by the resolver can enter this transaction.
// Sort rows to keep overlapping MySQL updates in a consistent lock order.
func (s Store) saveCloses(ctx context.Context, key Range, rows map[string]candidate) (CloseResult, error) {
	dates := make([]string, 0, len(rows))
	for d := range rows {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CloseResult{}, err
	}
	defer tx.Rollback()
	// Saving a whole response must not downgrade a better close on another
	// session. Apply the same decision to the price and its attribution.
	const replace = `incoming.source='Nasdaq'
 OR (incoming.source='Yahoo Finance' AND market_closes.source IN ('Yahoo Finance','Cboe','Yahoo Finance 昨收'))
 OR (incoming.source='Cboe' AND market_closes.source IN ('Cboe','Yahoo Finance 昨收'))`
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO market_closes(symbol,session,close,source) VALUES(?,?,?,?)
	AS incoming ON DUPLICATE KEY UPDATE
close=CASE WHEN `+replace+` THEN incoming.close ELSE market_closes.close END,
source=CASE WHEN `+replace+` THEN incoming.source ELSE market_closes.source END`)
	if err != nil {
		return CloseResult{}, err
	}
	defer stmt.Close()
	now := s.Client.Now()
	var saved CloseResult
	for _, d := range dates {
		x := rows[d]
		switch x.Source {
		case nasdaq, yahoo, cboe:
		case previous:
			if key.Symbol != "SPY" || d != key.To {
				continue
			}
		default:
			continue
		}
		if d != x.Date || d < key.From || d > min(key.To, x.through) || !calendar.IsSession(d) || !finite(x.Close) || x.Close <= 0 ||
			x.Stale || x.acquired.IsZero() || x.through != calendar.CompletedSession(x.acquired) || now.Before(x.acquired) || now.Sub(x.acquired) >= x.ttl {
			continue
		}
		if _, err = stmt.ExecContext(ctx, key.Symbol, d, x.Close, x.Source); err != nil {
			return CloseResult{}, err
		}
		if d == key.To {
			// A competing writer may have installed a higher-priority quote.
			// Read the winning pair while this transaction still owns the row.
			saved, err = readClose(tx.QueryRowContext(ctx, selectClose, key.Symbol, d))
			if err != nil {
				return CloseResult{}, errCloseReadback
			}
			if saved.Source == x.Source && saved.Price == x.Close {
				saved.Persistence = "saved"
			}
		}
	}
	return saved, tx.Commit()
}

func ReadDays(ctx context.Context, db *sql.DB, latest string) (map[string]Day, error) {
	rows, err := db.QueryContext(ctx, "SELECT date, close, vix FROM leaps_daily WHERE date <= ?", latest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	days := make(map[string]Day)
	for rows.Next() {
		var day Day
		if err := rows.Scan(&day.Date, &day.Close, &day.VIX); err != nil {
			return nil, err
		}
		days[day.Date] = day
	}
	return days, rows.Err()
}

func (s Store) SaveDays(ctx context.Context, days []Day) error {
	if s.ReadOnly {
		return errors.New("示例空间不允许导入行情")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statement, err := tx.PrepareContext(ctx, `INSERT INTO leaps_daily(date, close, vix) VALUES(?, ?, ?)
		AS incoming ON DUPLICATE KEY UPDATE close = COALESCE(incoming.close, leaps_daily.close),
			vix = COALESCE(incoming.vix, leaps_daily.vix)`)
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, day := range days {
		if _, err := statement.ExecContext(ctx, day.Date, day.Close, day.VIX); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func ReadVIX(ctx context.Context, db *sql.DB, to string) (map[string]float64, error) {
	quotes := make(map[string]float64)
	rows, e := db.QueryContext(ctx, "SELECT date,vix FROM leaps_daily WHERE date<=? AND vix IS NOT NULL", to)
	if e != nil {
		return nil, errors.New("入场日行情读取失败")
	}
	defer rows.Close()
	for rows.Next() {
		var date string
		var value float64
		if rows.Scan(&date, &value) != nil {
			return nil, errors.New("行情格式错误")
		}
		quotes[date] = value
	}
	if rows.Err() != nil {
		return nil, errors.New("行情读取中断")
	}
	return quotes, nil
}

// EachSPYClose reads the local series within the caller's snapshot.
func EachSPYClose(ctx context.Context, tx *sql.Tx, from, to string, visit func(string, float64) error) error {
	rows, err := tx.QueryContext(ctx, "SELECT date,close FROM leaps_daily WHERE close IS NOT NULL AND date BETWEEN ? AND ? ORDER BY date", from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var date string
		var price float64
		if err := rows.Scan(&date, &price); err != nil {
			return err
		}
		if err := visit(date, price); err != nil {
			return err
		}
	}
	return rows.Err()
}
