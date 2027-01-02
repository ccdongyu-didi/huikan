// Package guestanalytics owns guest visits and their limited browser attribution.
package guestanalytics

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"regexp"
	"slices"
	"time"
)

var Zone = time.FixedZone("CST", 8*3600)
var Key = regexp.MustCompile("^[0-9a-f]{32}$")
var ErrInvalid = errors.New("无效的使用记录")

type Store struct{ DB *sql.DB }

type Event struct {
	Seq    int    `json:"seq"`
	At     int64  `json:"at"`
	Active int64  `json:"active"`
	Code   string `json:"code"`
}
type Batch struct {
	ID      string    `json:"id"`
	Visitor VisitorID `json:"visitor,omitempty"`
	Source  string    `json:"source"`
	Device  string    `json:"device"`
	Events  []Event   `json:"events"`
}

// Missing means unidentified. Reject explicit null, empty and malformed IDs.
type VisitorID string

func (id *VisitorID) UnmarshalJSON(data []byte) error {
	var value string
	if json.Unmarshal(data, &value) != nil || !Key.MatchString(value) {
		return ErrInvalid
	}
	*id = VisitorID(value)
	return nil
}

func (b Batch) ValidIDs() bool {
	return Key.MatchString(b.ID) && (b.Visitor == "" || Key.MatchString(string(b.Visitor)))
}

// No free text, URLs, symbols, amounts, accounts or login identifiers.
var features = map[string]string{
	"journal": "journal", "overview": "overview", "period": "overview",
	"calendar": "calendar", "month": "calendar", "day": "calendar",
	"trades": "trades", "closed": "trades", "filter": "trades",
	"positions": "positions",
	"spy":       "spy", "symbol": "spy", "range": "spy", "chain": "chain",
	"risk": "risk", "scenario": "risk", "params": "risk", "size": "size", "adjust": "size", "reset": "size", "closeSize": "size",
	"leaps": "leaps", "signal": "leaps",
	"login": "login", "tick": "tick",
}

func day(t time.Time) time.Time {
	y, m, d := t.In(Zone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, Zone)
}

func (s Store) Record(ctx context.Context, now time.Time, b Batch) error {
	if !b.ValidIDs() || len(b.Events) < 1 || len(b.Events) > 10 ||
		!slices.Contains([]string{"login", "register", "direct"}, b.Source) ||
		!slices.Contains([]string{"mobile", "desktop", "other"}, b.Device) {
		return ErrInvalid
	}
	start := day(now)
	for _, e := range b.Events {
		if features[e.Code] == "" || e.Seq < 1 || e.Seq > 100000 || e.At < start.UnixMilli() ||
			e.At >= start.AddDate(0, 0, 1).UnixMilli() || e.At > now.Add(time.Minute).UnixMilli() ||
			e.At < now.Add(-30*time.Minute).UnixMilli() || e.Active < 0 || e.Active > e.At-start.UnixMilli() {
			return ErrInvalid
		}
	}
	// Never persist or return the raw tab identifier, even if a client reuses it tomorrow.
	digest := sha256.Sum256([]byte(start.Format("2006-01-02") + ":" + b.ID))
	key := hex.EncodeToString(digest[:16])
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Previous versions wrote events without a link. Never attribute those
	// retroactively. Concurrent first batches race on the unique visit key.
	var exists bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM guest_events WHERE visit_key=?)", key).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		var visitor sql.NullString
		if b.Visitor != "" {
			sum := sha256.Sum256([]byte("guest-visitor:" + b.Visitor))
			visitor = sql.NullString{String: hex.EncodeToString(sum[:16]), Valid: true}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO guest_visit_visitors (visit_key,visitor_key,expires_ms)
			VALUES (?,?,?) ON DUPLICATE KEY UPDATE visit_key=visit_key`, key, visitor, start.AddDate(0, 0, 30).UnixMilli()); err != nil {
			return err
		}
	}
	for _, e := range b.Events {
		if _, err = tx.ExecContext(ctx, `INSERT INTO guest_events
            (visit_key,seq,occurred_ms,received_ms,active_ms,action_code,source_code,device)
            VALUES (?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE seq=seq`,
			key, e.Seq, e.At, now.UnixMilli(), e.Active, e.Code, b.Source, b.Device); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s Store) Purge(ctx context.Context, now time.Time) error {
	links := purgeBatches(func() (sql.Result, error) {
		return s.DB.ExecContext(ctx, "DELETE FROM guest_visit_visitors WHERE expires_ms <= ? LIMIT 1000", now.UnixMilli())
	})
	before := day(now).AddDate(0, 0, -89).UnixMilli()
	events := purgeBatches(func() (sql.Result, error) {
		return s.DB.ExecContext(ctx, "DELETE FROM guest_events WHERE occurred_ms < ? LIMIT 1000", before)
	})
	return errors.Join(links, events)
}

// Small deletes release locks between chunks.
func purgeBatches(remove func() (sql.Result, error)) error {
	for {
		res, err := remove()
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n < 1000 {
			return err
		}
	}
}

func (s Store) Maintain(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		batch, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.Purge(batch, time.Now())
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Print("游客统计过期清理暂未完成")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
