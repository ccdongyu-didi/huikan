package query

import (
	"context"
	"database/sql"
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
	ClosingKey   string   `json:"closingKey"`
	TradeTarget  string   `json:"tradeTarget,omitempty"`
	RowVersion   int64    `json:"-"`
	WorkspaceKey string   `json:"-"`
	NetPnL       *float64 `json:"netPnL,omitempty"`
}

func ForPage(t ledger.Trade) PageTrade {
	return PageTrade{Trade: t, ClosingKey: t.ClosingLot().Key(), NetPnL: t.ReviewNet()}
}

type RatedTrade struct {
	Account string `json:"-"`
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
	return tradeList(ctx, s.db, filter)
}

// TradeListTx keeps the page rows and group membership in one snapshot.
func TradeListTx(ctx context.Context, tx *sql.Tx) ([]RatedTrade, error) {
	return tradeList(ctx, tx, ClosingQuery{})
}

type closingReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func tradeList(ctx context.Context, db closingReader, filter ClosingQuery) ([]RatedTrade, error) {
	trades := make([]RatedTrade, 0)
	filter.Limit = -1
	err := readClosings(ctx, db, filter, true, func(t RatedTrade) { trades = append(trades, t) })
	return trades, err
}

func (s Service) QueryClosingLots(ctx context.Context, filter ClosingQuery) (LotSummary, error) {
	var data LotSummary
	err := readClosings(ctx, s.db, filter, false, func(t RatedTrade) {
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
func readClosings(ctx context.Context, db closingReader, f ClosingQuery, page bool, visit func(RatedTrade)) error {
	columns := `SELECT id, ibkr_close_id, open_date, asset, option_type, side, trade_date, expiration, strike,
    CASE WHEN ibkr_realized IS NULL THEN entry ELSE 0 END, ` + "`exit`" + `, quantity, multiplier, fees - fee_rebate, ibkr_realized`
	source := " FROM trades"
	order := " ORDER BY trade_date, id"
	if page {
		columns += `, market, CASE WHEN EXISTS(SELECT 1 FROM review_group_pending p WHERE p.masked_row=trades.id AND p.masked_version=COALESCE(v.revision,0)) THEN '' ELSE note END,
    opened_at,ibkr_open_id,COALESCE(rating,''), COALESCE(tags_json,'[]'),n.review_note,COALESCE(v.revision,0),COALESCE(l.detail,''),COALESCE(ac.account,'')`
		source += ` LEFT JOIN ibkr_close_accounts ac ON ac.close_id=trades.ibkr_close_id AND trades.ibkr_close_id<>''
 LEFT JOIN review_group_state v ON v.scope_key=CONCAT('row:',trades.id)
    LEFT JOIN review_group_state l ON l.scope_key='lock'
    LEFT JOIN trade_ratings r ON r.is_closing = (ibkr_close_id <> '')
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
	rows, err := db.QueryContext(ctx, columns+source+order, args...)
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
			dest = append(dest, &t.Market, &t.Note, &t.OpenedAt, &t.IBKROpenID, &t.Rating, &tags, &t.ReviewNote, &t.RowVersion, &t.WorkspaceKey, &t.Account)
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if page {
			v, key := t.RowVersion, t.WorkspaceKey
			t.PageTrade = ForPage(t.Trade)
			t.RowVersion, t.WorkspaceKey = v, key
			t.Tags = json.RawMessage(tags)
		}
		visit(t)
	}
	return rows.Err()
}
