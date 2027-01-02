package ingestion

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"huikan/internal/calendar"
)

// Subjects includes settlement-only accounts. Only actual data or a reconciled
// statement can add a period. Neither a request nor an event proves a snapshot.
type reportProof struct {
	Scope      string
	Generation string
	Subjects   []AccountCurrency
	Periods    [][]calendar.Range
}

func newID() string { var id [16]byte; rand.Read(id[:]); return hex.EncodeToString(id[:]) }
func shiftDay(day string, n int) string {
	d, _ := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}

func (p *reportProof) add(key AccountCurrency, from, to string) {
	i, ok := slices.BinarySearchFunc(p.Subjects, key, func(a, b AccountCurrency) int {
		return cmp.Or(cmp.Compare(a.Account, b.Account), cmp.Compare(a.Currency, b.Currency))
	})
	if !ok {
		p.Subjects = slices.Insert(p.Subjects, i, key)
		p.Periods = slices.Insert(p.Periods, i, []calendar.Range(nil))
	}
	if from != "" {
		p.Periods[i] = append(p.Periods[i], calendar.Range{From: from, To: to})
	}
}

func navProof(points []NAVPoint) (p reportProof) {
	for _, v := range points {
		p.add(AccountCurrency{Account: v.Account, Currency: v.Currency}, v.Date, v.Date)
	}
	return
}

func cashProof(rows []CashFlowPeriod) (p reportProof) {
	for _, v := range rows {
		p.add(v.AccountCurrency, v.Range.From, v.Range.To)
	}
	return
}

func positionProof(batch positionBatch) (p reportProof) {
	for _, v := range batch.snapshots {
		p.add(AccountCurrency{Account: v.Account}, v.Date, v.Date)
	}
	for _, v := range batch.events {
		p.add(AccountCurrency{Account: v.Account}, "", "")
	}
	return
}

func tradeProof(ids []string, dates calendar.Range) (p reportProof) {
	for _, id := range ids {
		p.add(AccountCurrency{Account: id}, dates.From, dates.To)
	}
	return
}

func readProof(ctx context.Context, db flexReader, kind string) (p reportProof, err error) {
	var raw string
	err = db.QueryRowContext(ctx, "SELECT payload FROM ibkr_sync_receipts WHERE kind=?", kind).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &p)
		if err == nil && (len(p.Subjects) != len(p.Periods) || p.Generation == "") {
			err = errFlexScope
		}
	}
	return
}

func mergePeriods(in []calendar.Range) []calendar.Range {
	slices.SortFunc(in, func(a, b calendar.Range) int { return cmp.Compare(a.From, b.From) })
	out := in[:0]
	for _, v := range in {
		if n := len(out); n > 0 && v.From <= shiftDay(out[n-1].To, 1) {
			out[n-1].To = max(out[n-1].To, v.To)
		} else {
			out = append(out, v)
		}
	}
	return out
}

func saveProof(ctx context.Context, tx *sql.Tx, kind, scope string, p reportProof) error {
	if scope == "" {
		return nil
	}
	if len(p.Subjects) == 0 {
		return errFlexScope
	}
	prev, err := readProof(ctx, tx, kind)
	if err != nil {
		return err
	}
	p.Scope, p.Generation = scope, newID()
	if prev.Scope == scope && slices.Equal(p.Subjects, prev.Subjects) {
		p.Generation = prev.Generation
		for i, r := range prev.Periods {
			p.Periods[i] = append(p.Periods[i], r...)
		}
	}
	for i, r := range p.Periods {
		p.Periods[i] = mergePeriods(r)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ibkr_sync_receipts(kind,payload) VALUES (?,?) AS incoming ON DUPLICATE KEY UPDATE payload=incoming.payload`, kind, string(raw))
	return err
}

func (s *Service) commitDirect(ctx context.Context, kind string, p reportProof, write func(*sql.Tx, *TradeChanges) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changes, err := s.startReview(ctx, tx, kind)
	if err != nil {
		return err
	}
	if err = write(tx, changes); err != nil {
		return err
	}
	if snap, ok := ctx.Value(directFlexKey{}).(flexSnapshot); ok && snap.revision > 0 {
		if err = saveProof(ctx, tx, kind, snap.scopeKey(kind), p); err != nil {
			return err
		}
	}
	if err := finishReview(changes); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) readBackfillScope(ctx context.Context, tx *sql.Tx, kind, key string) (string, error) {
	if s.flex.binding != adminBinding {
		return "", nil
	}
	cfg, err := readFlexRecord(ctx, tx)
	if err != nil || cfg.state != "connected" {
		return "", err
	}
	secret, err := readFlexKey()
	if err != nil {
		return "", err
	}
	v, err := cfg.open(secret, s.flex.binding)
	if err != nil {
		return "", err
	}
	if kind == "trades" && flexTradeKey(v.credentials(kind)) == key || kind == "nav" && flexNAVKey(v.credentials(kind), v.Currency) == key {
		return v.scopeKey(kind), nil
	}
	return "", nil
}
