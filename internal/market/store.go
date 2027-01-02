package market

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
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

// SessionClose keeps database access on ctx even when the network budget expires.
func (s Store) SessionClose(ctx, network context.Context, symbol, date string) (float64, string, error) {
	end, dateErr := time.Parse(time.DateOnly, date)
	now := time.Now().UTC()
	if !ValidSymbol(symbol) || dateErr != nil || !calendar.IsSession(date) || date > calendar.CompletedSession(now) {
		return 0, "", errors.New("请核对标的与已收盘的持仓快照日期")
	}
	key := Range{symbol, end.AddDate(0, -1, 0).Format(time.DateOnly), date}
	primary := network
	cancel := func() {}
	if symbol == "SPY" {
		var local sql.NullFloat64
		if err := s.DB.QueryRowContext(ctx, "SELECT close FROM leaps_daily WHERE date = ?", date).Scan(&local); err == nil &&
			local.Valid && finite(local.Float64) && local.Float64 > 0 {
			return local.Float64, "本地 CSV", nil
		}
		if recent := RecentSPY(now); recent.To == date {
			key = recent
		}
	}
	var stored float64
	var source string
	if err := s.DB.QueryRowContext(ctx, "SELECT close,source FROM market_closes WHERE symbol=? AND session=?", symbol, date).Scan(&stored, &source); err == nil && finite(stored) && stored > 0 {
		return stored, source, nil
	}
	if Source(symbol) == "Nasdaq" {
		primary, cancel = context.WithTimeout(network, 3*time.Second)
	}
	candles, _, err := s.Client.Candles(primary, key, now)
	cancel()
	use := func(rows []Candle, feed string, fetchErr error) (float64, string) {
		if fetchErr != nil {
			var status quoteHTTPError
			switch {
			case errors.As(fetchErr, &status) && status.status == http.StatusTooManyRequests:
				return 0, feed + " 请求受限（HTTP 429）"
			case errors.Is(fetchErr, context.DeadlineExceeded):
				return 0, feed + " 请求超时"
			}
			return 0, feed + " 请求失败"
		}
		// Store the whole completed range, even when the requested session is missing.
		if err := s.SaveCloses(ctx, key, rows, feed); err != nil && ctx.Err() == nil {
			log.Printf("保存 %s 收盘价失败: %v", symbol, err)
		}
		if price, ok := closeOnSession(rows, date); ok {
			return price, feed
		}
		if n := len(rows); n > 0 && rows[n-1].Date < date {
			return 0, feed + " 仅到 " + rows[n-1].Date
		}
		return 0, feed + " 暂无当日收盘价"
	}
	price, reason := use(candles, Source(symbol), err)
	if price > 0 {
		return price, reason, nil
	}
	if Source(symbol) == "Nasdaq" {
		// Reserve up to four seconds of the shared ten-second valuation
		// budget for Cboe, even if both earlier providers stall.
		yahooCtx, stop := context.WithTimeout(network, 3*time.Second)
		daily, yahooErr := s.Client.YahooCandles(yahooCtx, key)
		stop()
		price, backup := use(daily, "Yahoo Finance", yahooErr)
		if price > 0 {
			return price, backup, nil
		}
		reason += "，" + backup
		equities, _, cboeErr := s.Client.cboeEquityCandles(network, key, now)
		price, backup = use(equities, "Cboe", cboeErr)
		if price > 0 {
			return price, backup, nil
		}
		reason += "，" + backup
		if symbol == "SPY" && date == calendar.CompletedSession(now) &&
			!errors.Is(yahooErr, quoteHTTPError{"Yahoo Finance", http.StatusTooManyRequests}) {
			if previous, err := s.Client.yahooSPYPreviousClose(network, date, time.Now()); err == nil {
				price, source := use([]Candle{{Date: date, Close: previous}}, "Yahoo Finance 昨收", nil)
				return price, source, nil
			}
			reason += "，未能核实 SPY 昨收价"
		}
	}
	return 0, "", fmt.Errorf("缺少 %s 的 %s 收盘价（%s）", date, symbol, reason)
}

func (s Store) SaveCloses(ctx context.Context, key Range, rows []Candle, source string) error {
	if len(rows) == 0 || s.ReadOnly {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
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
		return err
	}
	defer stmt.Close()
	completed := calendar.CompletedSession(time.Now())
	for _, c := range rows {
		if c.Date < key.From || c.Date > key.To || c.Date > completed || !calendar.IsSession(c.Date) || !finite(c.Close) || c.Close <= 0 {
			continue
		}
		if _, err = stmt.ExecContext(ctx, key.Symbol, c.Date, c.Close, source); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func closeOnSession(candles []Candle, date string) (float64, bool) {
	for _, candle := range candles {
		if candle.Date == date && finite(candle.Close) && candle.Close > 0 {
			return candle.Close, true
		}
	}
	return 0, false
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
