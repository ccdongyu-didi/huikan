package workbench

import (
	"context"
	"database/sql"
)

func (s *service) queryClosingLots(ctx context.Context, filter reviewFilter, account string, limit int) (reviewData, error) {
	data := reviewData{reviewRange: reviewRange{filter.From, filter.To}}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, ibkr_close_id, open_date, asset, option_type, side, trade_date, expiration, strike, CASE WHEN ibkr_realized IS NULL THEN entry ELSE 0 END, exit,
			quantity, multiplier, fees - fee_rebate, ibkr_realized
		FROM trades
		WHERE trade_date BETWEEN ? AND ? AND option_type IN ('call', 'put')
			AND strike > 0 AND expiration <> '' AND multiplier > 0
			AND (?='' OR asset=? COLLATE NOCASE) AND (?='' OR side=?) AND (?='' OR option_type=?)
			AND (?='' OR EXISTS(SELECT 1 FROM ibkr_close_accounts a WHERE a.close_id=trades.ibkr_close_id AND a.account=?))
		ORDER BY trade_date, id LIMIT ?`, filter.From, filter.To, filter.Asset, filter.Asset, filter.Side, filter.Side,
		filter.OptionType, filter.OptionType, account, account, limit)
	if err != nil {
		return data, err
	}
	defer rows.Close()
	for rows.Next() {
		var item reviewTrade
		var realized sql.NullFloat64
		if err := rows.Scan(&item.ID, &item.CloseID, &item.OpenDate, &item.Asset, &item.OptionType, &item.Side, &item.Date, &item.Expiration,
			&item.Strike, &item.Entry, &item.Exit, &item.Quantity, &item.Multiplier, &item.Fees, &realized); err != nil {
			return data, err
		}
		premium := item.Exit - item.Entry
		if item.Side == "short" {
			premium = -premium
		}
		item.NetPnL = premium*item.Quantity*item.Multiplier - item.Fees
		if realized.Valid {
			item.NetPnL = realized.Float64
			item.PnLSource = "IBKR 已实现盈亏，开仓明细缺失"
		}
		data.NetPnL += item.NetPnL
		switch {
		case item.NetPnL > 0:
			data.Wins++
		case item.NetPnL < 0:
			data.Losses++
		}
		data.Trades = append(data.Trades, item)
	}
	return data, rows.Err()
}
