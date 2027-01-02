package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	authpolicy "huikan/internal/identity"
	"huikan/internal/ingestion"
	"huikan/internal/mysqlstore"
	"huikan/internal/review"
	"huikan/internal/tradeapp"
)

func TestReviewUpgrade(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkReviewUpgrade(t, db)
}
func TestMySQLReviewUpgrade(t *testing.T) {
	st := disposableMySQL(t)
	db, err := st.Workspace("w_abc_personal")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{"ibkr_trade_execution_refs", "review_group_members", "review_groups", "review_group_state", "review_group_pending"} {
		checkRowCount(t, db, table, 0)
		if _, err := db.Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	if missing, err := st.ExistingWorkspace("w_missing_personal"); err == nil {
		missing.Close()
		t.Fatal("created missing database")
	}
	db, err = st.ExistingWorkspace("w_abc_personal")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkReviewUpgrade(t, db)
}
func checkReviewUpgrade(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.Exec("DELETE FROM review_group_state"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 260; i++ {
		if _, err := tx.Exec("INSERT INTO ibkr_trade_executions VALUES (?,?,?,?,?)", "one", "A", fmt.Sprint(i), "2025-10-10", "{}"); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec("INSERT INTO ibkr_trade_executions VALUES ('other','A','1','2025-10-10','{}')"); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	interruptReviewIndex(t, db)
	for i := 0; i < 2; i++ {
		if err := initializeReview(db); err != nil {
			t.Fatal(err)
		}
	}
	checkRowCount(t, db, "ibkr_trade_execution_refs", 261)
	checkRowCount(t, db, "review_group_state WHERE scope_key='lock'", 1)
	tx, err = db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := review.Lock(ctx, tx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := review.Bump(ctx, tx, "row:test"); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := review.Revision(ctx, tx, "row:test"); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}
func checkReviewOpenOrder(t *testing.T, user authpolicy.Session, g authpolicy.Schedule, store *mysqlstore.Store) {
	t.Helper()
	cold := newMemberStore(store.Workspace)
	defer cold.Close()
	if _, err := cold.OpenScheduled(g); err == nil {
		t.Fatal("scheduled path fell back to create")
	}
	cold.Existing = func(name string) (*sql.DB, error) { return nil, errors.New("upgrade interrupted") }
	if _, err := cold.OpenScheduled(g); err == nil {
		t.Fatal("failed connection cached")
	}
	cold.Existing = store.ExistingWorkspace
	type outcome struct {
		svc *service
		err error
	}
	result := make(chan outcome, 2)
	go func() { s, e := cold.OpenScheduled(g); result <- outcome{s, e} }()
	go func() { s, e := cold.Open(user); result <- outcome{s, e} }()
	a, b := <-result, <-result
	if a.err != nil || b.err != nil || a.svc != b.svc {
		t.Fatalf("concurrent bind: %v %v", a.err, b.err)
	}
	checkRowCount(t, a.svc.db, "review_group_state WHERE scope_key='lock'", 1)
}

func interruptReviewIndex(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()
	crash := errors.New("injected")
	err := review.Initialize(ctx, db, func(ctx context.Context, tx *sql.Tx, cursor string) (string, bool, error) {
		next, done, err := ingestion.IndexReviewBatch(ctx, tx, cursor)
		if err == nil && cursor != "" {
			return next, done, crash
		}
		return next, done, err
	})
	if !errors.Is(err, crash) {
		t.Fatalf("expected interrupted index: %v", err)
	}
	checkRowCount(t, db, "ibkr_trade_execution_refs", 256)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	_, err = review.Lock(ctx, tx)
	tx.Rollback()
	if !errors.Is(err, review.ErrNotReady) {
		t.Fatalf("no writes allowed while incomplete: %v", err)
	}
}

func reviewContent(t *testing.T, d tradeapp.Day) string {
	t.Helper()
	// Runtime target tokens must be different in the destination workspace.
	for _, i := range d.Items {
		for n := range i.Rows {
			i.Rows[n].Token = ""
		}
	}
	return reviewJSON(t, d.Items)
}

func seedLegacyPersonalReview(t *testing.T, db *sql.DB) string {
	t.Helper()
	s := &service{db: db}
	seedReviewCycle(t, s)
	d := getReviewDay(t, s, reviewDay)
	lot := d.Items[0].Rows[0]
	tradeWrite(t, s, "PATCH", lot.ID, `{"note":"原先的整笔复盘","rating":"B","tags":[{"kind":"repeat","name":"耐心"}]}`, 200, lot.Token)
	before := reviewContent(t, getReviewDay(t, s, reviewDay))
	// More than one index batch, without changing the current source evidence.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := 0; i < 255; i++ {
		if _, err = tx.Exec("INSERT INTO ibkr_trade_executions VALUES ('legacy-b','B',?,'2025-10-10','{}')", fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"ibkr_trade_execution_refs", "review_group_members", "review_groups", "review_group_pending", "review_group_state"} {
		reviewExec(t, s, "DROP TABLE "+table)
	}
	return before
}

func checkMigratedPersonalReview(t *testing.T, st *mysqlstore.Store, auth, admin *sql.DB, key, before string) {
	t.Helper()
	origin, err := url.Parse(flexOrigin)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	fetch := func(context.Context, ingestion.FlexCredentials, time.Time, time.Time) ([]byte, error) {
		calls.Add(1)
		return nil, errors.New("unexpected download after migration")
	}
	h, stop, err := ScheduledHandler(origin, auth, admin, nil, nil, st.Workspace, st.ExistingWorkspace, fetch, "")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	a := h.(*authServer)
	a.schedule.workers.Wait()
	c := flexClient{server: a, key: key}
	user := c.current(t)
	c.scope = user.Scope()
	c.check(t, 200, "GET", "/api/health", "", "")
	body := c.check(t, 200, "GET", groupsPath+"?date="+reviewDay, "", "")
	var d tradeapp.Day
	if err = json.Unmarshal([]byte(body), &d); err != nil || len(d.Items) != 4 || len(d.Groups) != 0 || len(d.Suggestions) != 1 {
		t.Fatalf("lost migrated history: %v (%d items, %d groups, %d suggestions)", err, len(d.Items), len(d.Groups), len(d.Suggestions))
	}
	i := d.Items[0]
	if i.Source != "broker_verified" || i.Rating != "B" || i.Note == nil || *i.Note != "原先的整笔复盘" || len(i.Tags) != 1 || i.Tags[0].Name != "耐心" || i.NetPnL == nil || fmt.Sprintf("%.2f", *i.NetPnL) != "180.00" || reviewContent(t, d) != before {
		t.Fatal("original review changed", i)
	}
	s, err := a.members.Open(user)
	if err != nil {
		t.Fatal(err)
	}
	checkRowCount(t, s.db, "review_group_state WHERE scope_key='lock'", 1)
	checkRowCount(t, s.db, "review_group_state WHERE scope_key='archive' AND revision=1", 1)
	checkRowCount(t, s.db, "review_groups", 0)
	checkRowCount(t, s.db, "ibkr_trade_executions", 261)
	checkRowCount(t, s.db, "ibkr_trade_execution_refs", 261)
	checkRowCount(t, auth, "ibkr_schedule_index", 0)
	if calls.Load() != 0 {
		t.Fatal("old schedule authorized a download")
	}
}

func TestMySQLReviewRollbackAudit(t *testing.T) {
	// An older release can bypass all current transaction hooks. Verify the
	// offline query against an inconsistent snapshot, then discard that copy.
	st := disposableMySQL(t)
	db, err := st.Workspace("rollback")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initializeReview(db); err != nil {
		t.Fatal(err)
	}
	s := &service{db: db}
	seedReviewCycle(t, s)
	d := acceptReview(t, s, getReviewDay(t, s, reviewDay))
	changeGroupNote(t, s, d, d.Groups[0].Group, "回退前组评", 200)
	d = getReviewDay(t, s, reviewDay)
	lot := d.Items[0].Rows[0]
	tradeWrite(t, s, "PATCH", lot.ID, `{"note":"回退前记录","rating":"B"}`, 204, lot.Token)
	check, err := os.ReadFile("../../docs/reviews/add-trade-review-groups/check-rollback.sql")
	if err != nil {
		t.Fatal(err)
	}
	audit := func(q interface{ QueryRow(string, ...any) *sql.Row }, want [6]int) {
		t.Helper()
		var n [6]int
		if err := q.QueryRow(string(check)).Scan(&n[0], &n[1], &n[2], &n[3], &n[4], &n[5]); err != nil || n != want {
			t.Fatalf("rollback audit: %v, got %v, want %v", err, n, want)
		}
	}
	ok := [6]int{0, 0, 0, 0, 1, 1}
	audit(db, ok)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for n, stmt := range []string{
		"DELETE FROM trades WHERE id=?",
		"UPDATE trades SET ibkr_close_id='new-key' WHERE id=?",
		"UPDATE trades SET trade_date='2026-03-03' WHERE id=?",
	} {
		if _, err := tx.Exec(stmt, d.Items[n].Rows[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec("DELETE FROM ibkr_trade_execution_refs WHERE trade_id='a'"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE ibkr_trade_execution_refs SET close_key='bad' WHERE trade_id='b'"); err != nil {
		t.Fatal(err)
	}
	audit(tx, [6]int{3, 1, 0, 2, 1, 1})
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	audit(db, ok)
	// A restored, checked snapshot gets a fresh namespace while offline.
	fresh, err := review.NewID()
	if err != nil {
		t.Fatal(err)
	}
	reviewExec(t, s, "UPDATE review_group_state SET detail=? WHERE scope_key='lock'", fresh)
	tradeWrite(t, s, "PATCH", lot.ID, `{"note":"旧页"}`, 409, lot.Token)
	changeGroupNote(t, s, d, d.Groups[0].Group, "旧页", 409)
	latest := getReviewDay(t, s, reviewDay)
	if len(latest.Groups) != 1 || latest.Groups[0].Note != "回退前组评" || latest.Items[0].Note == nil || *latest.Items[0].Note != "回退前记录" || latest.Version == d.Version {
		t.Fatal(latest)
	}
	audit(db, ok)
}
