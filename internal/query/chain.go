package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"huikan/internal/ledger"
	"huikan/internal/positions"
)

var ErrChainChanged = errors.New("交易已变化，请重新查询")

type ArchiveReader func(context.Context, *sql.Tx, ledger.ChainLot, string) (ledger.ChainArchive, error)

func (s Service) TradeChain(ctx context.Context, id string, open bool, target string, read ArchiveReader) (ledger.Chain, error) {
	in, err := s.chainFacts(ctx, id, open, target, read)
	if err != nil {
		return ledger.Chain{}, err
	}
	return ledger.BuildChain(in), nil
}

func (s Service) chainFacts(ctx context.Context, id string, open bool, target string, read ArchiveReader) (ledger.ChainInput, error) {
	in := ledger.ChainInput{Open: open, Target: target}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return in, err
	}
	defer tx.Rollback()
	in, err = ChainFactsTx(ctx, tx, id, open, target, read)
	if err != nil {
		return in, err
	}
	return in, tx.Commit()
}

// ChainFactsTx keeps a day of suggestions and their evidence on one snapshot.
func ChainFactsTx(ctx context.Context, tx *sql.Tx, id string, open bool, target string, read ArchiveReader) (ledger.ChainInput, error) {
	in := ledger.ChainInput{Open: open, Target: target}
	rows, err := tx.QueryContext(ctx, `SELECT t.id,t.asset,t.side,t.trade_date,t.option_type,t.strike,t.expiration,t.multiplier,
 CASE WHEN t.ibkr_realized IS NULL THEN t.entry ELSE 0 END,t.`+"`exit`"+`,t.quantity,t.fees-t.fee_rebate,t.ibkr_realized,
 t.open_date,t.opened_at,t.ibkr_open_id,t.ibkr_close_id,COALESCE(ac.account,''),COALESCE(r.rating,''),COALESCE(g.tags_json,'[]')
 FROM trades a LEFT JOIN ibkr_close_accounts own ON own.close_id=a.ibkr_close_id
 JOIN trades t ON t.id=a.id OR (a.ibkr_close_id<>'' AND t.asset=a.asset AND t.side=a.side AND t.option_type=a.option_type AND t.strike=a.strike AND t.expiration=a.expiration AND t.multiplier=a.multiplier)
 LEFT JOIN ibkr_close_accounts ac ON ac.close_id=t.ibkr_close_id
 LEFT JOIN trade_ratings r ON r.is_closing=(t.ibkr_close_id<>'') AND r.ref_id=CASE WHEN t.ibkr_close_id='' THEN t.id ELSE t.ibkr_close_id END
 LEFT JOIN trade_tags g ON g.is_closing=(t.ibkr_close_id<>'') AND g.ref_id=CASE WHEN t.ibkr_close_id='' THEN t.id ELSE t.ibkr_close_id END
 WHERE a.id=? AND (t.id=a.id OR (a.ibkr_close_id<>'' AND t.ibkr_close_id=a.ibkr_close_id)
   OR (own.account<>'' AND ac.account=own.account)) ORDER BY t.trade_date,t.id`, id)
	if err != nil {
		return in, err
	}
	defer rows.Close()
	for rows.Next() {
		var l ledger.ChainLot
		var tags string
		if err := rows.Scan(&l.ID, &l.Asset, &l.Side, &l.Date, &l.OptionType, &l.Strike, &l.Expiration, &l.Multiplier, &l.Entry, &l.Exit, &l.Quantity, &l.Fees, &l.IBKRRealized, &l.OpenDate, &l.OpenedAt, &l.IBKROpenID, &l.IBKRCloseID, &l.Account, &l.Rating, &tags); err != nil {
			return in, err
		}
		if !json.Valid([]byte(tags)) {
			return in, errors.New("invalid trade tags")
		}
		l.Tags = json.RawMessage(tags)
		if l.ID == id {
			in.Anchor = l
		}
		in.Lots = append(in.Lots, l)
	}
	if err := rows.Err(); err != nil {
		return in, err
	}
	a := in.Anchor
	if a.ID == "" {
		return in, sql.ErrNoRows
	}
	if a.OptionType == "" || a.Strike <= 0 || a.Expiration == "" || a.Multiplier <= 0 || open && (a.OpenDate == "" || a.Entry <= 0) {
		return in, ErrChainChanged
	}
	if a.Account != "" && a.IBKRCloseID != "" {
		in.Archive, err = read(ctx, tx, a, target)
		if err != nil {
			return in, err
		}
		if in.Archive.Issue == "" {
			err = chainSnapshots(ctx, tx, &in)
			if err != nil {
				return in, err
			}
		}
	}
	return in, nil
}

func chainSnapshots(ctx context.Context, tx *sql.Tx, in *ledger.ChainInput) error {
	arc := in.Archive
	first, err := time.Parse(time.DateOnly, arc.From)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT report_date,payload FROM pmcc_position_days WHERE account=? AND report_date BETWEEN ? AND ? ORDER BY report_date`, in.Anchor.Account, first.AddDate(0, 0, -1).Format(time.DateOnly), arc.To)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var date string
		var data []byte
		var day positions.Snapshot
		if err := rows.Scan(&date, &data); err != nil {
			return err
		}
		if err := json.Unmarshal(data, &day); err != nil {
			return err
		}
		if day.Account != in.Anchor.Account || day.Date != date || day.Positions == nil {
			in.Archive.Issue = "SNAPSHOT_CONFLICT"
			return nil
		}
		p, ok := day.Positions[arc.Contract]
		a := in.Anchor
		right := "C"
		if a.OptionType == "put" {
			right = "P"
		}
		if ok && (p.Multiplier != a.Multiplier || p.Strike != 0 && p.Strike != a.Strike ||
			p.Symbol != "" && p.Symbol != a.Asset || p.Expiry != "" && p.Expiry != a.Expiration || p.PutCall != "" && p.PutCall != right) {
			in.Archive.Issue = "SNAPSHOT_CONFLICT"
			return nil
		}
		in.Snapshots = append(in.Snapshots, ledger.ChainSnapshot{Date: date, SignedQty: p.Quantity})
	}
	return rows.Err()
}
