package workbench

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"huikan/internal/ledger"
	"slices"
	"sync"
	"testing"
	"time"

	"huikan/internal/review"
	"huikan/internal/tradeapp"
)

// Hold the first writer on its first ledger read, *after* acquiring the
// workspace lock. The second writer must already be on another connection
// when the first is released. Both execute the real commit/reconciliation path.
func orderedReviewWriters(t *testing.T, s *service, first, second func(context.Context, tradeapp.Service) error) error {
	t.Helper()
	s.db.SetMaxOpenConns(2)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	held, release := make(chan struct{}), make(chan struct{})
	slow := s.trading()
	var once sync.Once
	slow.Read = func(ctx context.Context, tx *sql.Tx, date string, refs, rows []string, mode tradeapp.ReadMode) (map[string]*tradeapp.Item, error) {
		once.Do(func() {
			close(held)
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
		return s.reviewItems(ctx, tx, date, refs, rows, mode)
	}
	a, b := make(chan error, 1), make(chan error, 1)
	go func() { a <- first(ctx, slow) }()
	select {
	case <-held:
	case err := <-a:
		t.Fatalf("first writer returned before lock: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	start := time.Now()
	go func() { b <- second(ctx, s.trading()) }()
	for s.db.Stats().InUse != 2 {
		select {
		case err := <-b:
			t.Fatalf("second writer not serialized: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	select {
	case err := <-b:
		t.Fatalf("second writer passed lock: %v", err)
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	if err := <-a; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-b:
		t.Logf("second writer returned after %v (80ms controlled hold)", time.Since(start).Round(time.Millisecond))
		return err
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return nil
}

func TestMySQLReviewConcurrency(t *testing.T) {
	store := disposableMySQL(t)
	workspace := func(t *testing.T, name string) *service {
		db, err := store.Workspace(name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if err = initializeReview(db); err != nil {
			t.Fatal(err)
		}
		return &service{db: db}
	}
	t.Run("new memberships and notes", func(t *testing.T) {
		s := workspace(t, "race")
		d := seedManualDay(t, s, "a", "b", "c")
		makeGroup := func(ctx context.Context, svc tradeapp.Service) error {
			_, e := svc.Adjust(ctx, adjustment(d, d.Singles[:2]))
			return e
		}
		other := func(ctx context.Context, svc tradeapp.Service) error {
			_, e := svc.Adjust(ctx, adjustment(d, d.Singles[1:]))
			return e
		}
		if err := orderedReviewWriters(t, s, makeGroup, other); !errors.Is(err, review.ErrStale) {
			t.Fatal(err)
		}
		d = getReviewDay(t, s, reviewDay)
		if len(d.Groups) != 1 || len(d.Singles) != 1 || d.Singles[0] != "trade:c" {
			t.Fatal(d)
		}
		g := d.Groups[0].Group
		edit := func(note string) func(context.Context, tradeapp.Service) error {
			return func(ctx context.Context, svc tradeapp.Service) error {
				_, e := svc.Edit(ctx, tradeapp.Edit{Scope: d.Scope, Expected: expected(g), GroupPatch: review.GroupPatch{Patch: review.Patch{Note: &note}}})
				return e
			}
		}
		if err := orderedReviewWriters(t, s, edit("先保存"), edit("后覆盖")); !errors.Is(err, review.ErrStale) {
			t.Fatal(err)
		}
		d = getReviewDay(t, s, reviewDay)
		g = d.Groups[0].Group
		if g.Note != "先保存" || g.Version != 2 {
			t.Fatal(g)
		}
		move := func(ctx context.Context, svc tradeapp.Service) error {
			x := reviewTrade("a")
			x.Date = "2026-03-03"
			_, err := svc.Save(ctx, &x, d.Items[0].Rows[0].Token, false)
			return err
		}
		if err := orderedReviewWriters(t, s, move, edit("旧页面")); !errors.Is(err, review.ErrStale) {
			t.Fatal(err)
		}
		d = getReviewDay(t, s, reviewDay)
		if len(d.History) != 1 || len(d.Groups) != 0 || d.History[0].Note != "先保存" || len(d.Pending) != 1 {
			t.Fatal(d)
		}
	})
	for _, tc := range []struct {
		name             string
		syncFirst, moved bool
	}{
		{"sync_first", true, false}, {"sync_moves_date_first", true, true}, {"human_first", false, false}, {"human_before_move", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := workspace(t, tc.name)
			fills, d := seedReviewFallback(t, s, 3)
			groupCall(t, s, "PUT", adjustment(d, d.Singles[:2]), 200)
			d = getReviewDay(t, s, reviewDay)
			changeGroupNote(t, s, d, d.Groups[0].Group, "原组评", 200)
			d = getReviewDay(t, s, reviewDay)
			g := d.Groups[0].Group
			refs := append(append([]string{}, g.Members...), d.Singles...)
			request := adjustment(d, refs)
			request.Source = []tradeapp.Expected{expected(g)}
			request.Groups[0].ID = g.ID
			upgrade := upgradeReview(t, fills[0], tc.moved)
			human := func(ctx context.Context, svc tradeapp.Service) error { _, err := svc.Adjust(ctx, request); return err }
			auto := func(ctx context.Context, svc tradeapp.Service) error {
				s.ingest().BeginReview = svc.BeginImport
				w := syncReview(ctx, s, upgrade)
				if w.Code != 200 {
					return fmt.Errorf("sync %d: %s", w.Code, w.Body)
				}
				return nil
			}
			if tc.syncFirst {
				if err := orderedReviewWriters(t, s, auto, human); !errors.Is(err, review.ErrStale) {
					t.Fatal(err)
				}
				groupCall(t, s, "PUT", request, 409)
			} else if err := orderedReviewWriters(t, s, human, auto); err != nil {
				t.Fatal(err)
			}
			now := getReviewDay(t, s, reviewDay)
			want := 3
			if tc.syncFirst {
				want--
			}
			if tc.moved && (!tc.syncFirst || slices.Contains(g.Members, "close:"+ledger.CloseKey("A", "early"))) {
				want--
			}
			if want == 1 {
				if len(now.History) != 1 || now.History[0].Note != g.Note || len(now.Groups) != 0 {
					t.Fatal(now)
				}
			} else if len(now.Groups) != 1 || now.Groups[0].Note != g.Note || len(now.Groups[0].Members) != want {
				t.Fatal(now)
			}
			if tc.moved {
				other := getReviewDay(t, s, "2026-03-03")
				if len(other.Singles) != 0 || len(other.Groups) != 1 || !other.Groups[0].Automatic ||
					len(other.Groups[0].LotIDs) != 2 || !slices.Equal(other.Groups[0].Members, []string{"close:" + ledger.CloseKey("A", "early")}) {
					t.Fatal(other)
				}
			}
			checkRowCount(t, s.db, "ibkr_import_history", 2)
			checkRowCount(t, s.db, "ibkr_sync_status", 1)
			checkRowCount(t, s.db, "trades", 4)
		})
	}
	t.Run("failed membership and receipt", func(t *testing.T) {
		s := workspace(t, "atomic")
		fills, d := seedReviewFallback(t, s, 2)
		groupCall(t, s, "PUT", adjustment(d, d.Singles), 200)
		d = getReviewDay(t, s, reviewDay)
		reviewExec(t, s, "CREATE TRIGGER reject_change BEFORE INSERT ON review_group_pending FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='abort'")
		if w := syncReview(context.Background(), s, upgradeReview(t, fills[0], true)); w.Code != 500 {
			t.Fatal(w.Body)
		}
		if now := getReviewDay(t, s, reviewDay); now.Version != d.Version || len(now.Groups) != 1 {
			t.Fatal(now)
		}
		checkRowCount(t, s.db, "ibkr_import_history", 1)
		checkRowCount(t, s.db, "ibkr_sync_status", 0)
		checkRowCount(t, s.db, "trades", 2)
	})
}
