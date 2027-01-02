package tradeapp

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	"huikan/internal/ledger"
	"huikan/internal/review"
)

type ReadMode int

const (
	BeforeWrite ReadMode = iota
	WithDates
	WithCycles
)

type Target struct {
	ID         string  `json:"id"`
	ClosingKey string  `json:"closingKey"`
	Token      string  `json:"tradeTarget"`
	OpenDate   string  `json:"openDate,omitempty"`
	OpenedAt   string  `json:"openedAt,omitempty"`
	Quantity   float64 `json:"quantity"`
	Note       string  `json:"note,omitempty"`
}
type Item struct {
	*ledger.ReviewClosing
	review.Marks
	Evidence    string   `json:"-"`
	Source      string   `json:"dateSource"`
	ArchiveDate string   `json:"archiveDate,omitempty"`
	Time        string   `json:"time,omitempty"`
	Rows        []Target `json:"lots"`
	Reason      string   `json:"reason,omitempty"`
	Cycle       string   `json:"-"`
	Proof       string   `json:"-"`
	Status      string   `json:"status,omitempty"`
	Through     string   `json:"asOf,omitempty"`
	GroupID     string   `json:"groupId,omitempty"`
	Kept        bool     `json:"keepSingle,omitempty"`
	Blocked     bool     `json:"blocked,omitempty"`
}

func (i *Item) eligible() bool {
	return i != nil && !i.Conflict && (i.Source == "manual" || (i.Account != "" && i.Source != "conflict" && i.Source != "unmapped"))
}

type Reader func(ctx context.Context, tx *sql.Tx, date string, refs, rows []string, mode ReadMode) (map[string]*Item, error)

// Service is bound to the authenticated workspace. Read uses the caller's
// transaction and does not open a second connection or perform any remote work.
type Service struct {
	DB        *sql.DB
	Read      Reader
	Ungrouped func(context.Context, *sql.Tx) ([]string, error)
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s Service) write(ctx context.Context, fn func(*sql.Tx, string) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	space, err := review.Lock(ctx, tx)
	if err != nil {
		return err
	}
	if err := fn(tx, space); err != nil {
		return err
	}
	return tx.Commit()
}

func checkTarget(ctx context.Context, tx *sql.Tx, space, id, expected string) (string, error) {
	closeID, err := ledger.ClosingID(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", review.ErrStale
	}
	if err != nil {
		return "", err
	}
	version, err := review.Revision(ctx, tx, "row:"+id)
	if err != nil {
		return "", err
	}
	if expected == "" || review.Target(space, id, review.ReferenceFor(id, closeID).Key(), version) != expected {
		return "", review.ErrStale
	}
	return closeID, nil
}
