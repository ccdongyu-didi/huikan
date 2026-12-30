package query

import (
	"context"
	"encoding/json"

	"huikan/internal/ledger"
)

type ClosingQuery struct {
	From, To, Asset, Side, OptionType, Account string
	Limit                                      int
}

// PageTrade carries server-derived values for display and evidence matching.
type PageTrade struct {
	ledger.Trade
	ClosingKey string   `json:"closingKey"`
	NetPnL     *float64 `json:"netPnL,omitempty"`
}

func ForPage(t ledger.Trade) PageTrade {
	lot := t.ClosingLot()
	row := PageTrade{Trade: t, ClosingKey: lot.Key()}
	if (t.OptionType == "call" || t.OptionType == "put") && t.Strike > 0 && t.Expiration != "" && t.Multiplier > 0 {
		row.NetPnL = &lot.NetPnL
	}
	return row
}

type RatedTrade struct {
	PageTrade
	ReviewNote *string         `json:"reviewNote,omitempty"`
	Rating     string          `json:"rating"`
	Tags       json.RawMessage `json:"tags"`
}

type LotSummary struct {
	Trades       []ledger.Lot
	NetPnL       float64
	Wins, Losses int
}

// TradeList keeps the full editable list (including legacy rows) when unfiltered.
func (s Service) TradeList(ctx context.Context, filter ClosingQuery) ([]RatedTrade, error) {
	trades := make([]RatedTrade, 0)
	filter.Limit = -1
	err := s.readClosings(ctx, filter, true, func(t RatedTrade) { trades = append(trades, t) })
	return trades, err
}

func (s Service) QueryClosingLots(ctx context.Context, filter ClosingQuery) (LotSummary, error) {
	var data LotSummary
	err := s.readClosings(ctx, filter, false, func(t RatedTrade) {
		item := t.Trade.ClosingLot()
		data.NetPnL += item.NetPnL
		if item.NetPnL > 0 {
			data.Wins++
		} else if item.NetPnL < 0 {
			data.Losses++
		}
		data.Trades = append(data.Trades, item)
	})
	return data, err
}

// Only the editable page needs private notes, ratings and tags.
func (s Service) readClosings(ctx context.Context, f ClosingQuery, page bool, visit func(RatedTrade)) error {
	columns := `SELECT id, ibkr_close_id, open_date, asset, option_type, side, trade_date, expiration, strike,
    CASE WHEN ibkr_realized IS NULL THEN entry ELSE 0 END, ` + "`exit`" + `, quantity, multiplier, fees - fee_rebate, ibkr_realized`
	source := " FROM trades"
	order := " ORDER BY trade_date, id"
	if page {
		columns += `, market, note, opened_at, ibkr_open_id, COALESCE(rating,''), COALESCE(tags_json,'[]'), n.review_note`
		source += ` LEFT JOIN trade_ratings r ON r.is_closing = (ibkr_close_id <> '')
    AND r.ref_id =    CASE WHEN ibkr_close_id = '' THEN id ELSE ibkr_close_id END
    LEFT JOIN closing_notes n ON n.ref_id=trades.ibkr_close_id AND trades.ibkr_close_id<>''
    LEFT JOIN trade_tags t ON t.is_closing = (ibkr_close_id <> '')
    AND t.ref_id =    CASE WHEN ibkr_close_id = '' THEN id ELSE ibkr_close_id END`
		order = " ORDER BY trade_date DESC, created_at DESC, id DESC"
	}
	var args []any
	if !page || f != (ClosingQuery{Limit: -1}) {
		source += ` WHERE option_type IN ('call','put') AND strike>0 AND expiration<>'' AND multiplier>0`
		for _, term := range []struct{ value, condition string }{
			{f.From, "trade_date>=?"}, {f.To, "trade_date<=?"}, {f.Asset, "UPPER(asset)=UPPER(?)"}, {f.Side, "side=?"}, {f.OptionType, "option_type=?"},
			{f.Account, "EXISTS(SELECT 1 FROM ibkr_close_accounts a WHERE a.close_id=trades.ibkr_close_id AND a.account=?)"},
		} {
			if term.value != "" {
				source += " AND " + term.condition
				args = append(args, term.value)
			}
		}
	}
	if f.Limit >= 0 {
		order += " LIMIT ?"
		args = append(args, f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, columns+source+order, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t RatedTrade
		dest := []any{&t.ID, &t.IBKRCloseID, &t.OpenDate, &t.Asset, &t.OptionType, &t.Side,
			&t.Date, &t.Expiration, &t.Strike, &t.Entry, &t.Exit, &t.Quantity,
			&t.Multiplier, &t.Fees, &t.IBKRRealized}
		var tags string
		if page {
			dest = append(dest, &t.Market, &t.Note, &t.OpenedAt, &t.IBKROpenID, &t.Rating, &tags, &t.ReviewNote)
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if page {
			t.PageTrade = ForPage(t.Trade)
			t.Tags = json.RawMessage(tags)
		}
		visit(t)
	}
	return rows.Err()
}
