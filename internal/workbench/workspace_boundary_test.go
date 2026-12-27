package workbench

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	authpolicy "huikan/internal/identity"
	"huikan/internal/workspace"
)

func TestWorkspaceRollback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ADMIN_PASSWORD", "test-secret")
	db, err := openIdentity(filepath.Join(dir, "system.db"), filepath.Join(dir, "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkWorkspaceRollback(t, db, fixtureWorkspace(dir), "SELECT RAISE(ABORT,'forced failure')")
}

func TestMySQLWorkspaceRollback(t *testing.T) {
	store := disposableMySQL(t)
	db, err := testIdentityDB(store)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkWorkspaceRollback(t, db, store.Workspace, "SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='forced failure'")
}

func checkWorkspaceRollback(t *testing.T, db *sql.DB, connect func(string) (*sql.DB, error), failure string) {
	t.Helper()
	exec := func(db *sql.DB, q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	count := func(db *sql.DB, source string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + source).Scan(&n); err != nil || n != want {
			t.Fatalf("%s got %d want %d: %v", source, n, want, err)
		}
	}
	a := authpolicy.Store{DB: db}
	code, err := a.Invite()
	if err != nil {
		t.Fatal(err)
	}
	exec(db, "CREATE TRIGGER fail_session BEFORE INSERT ON sessions FOR EACH ROW BEGIN "+failure+"; END")
	if key, err := a.Register("tester", "test-secret", code); err == nil || !strings.Contains(err.Error(), "forced failure") || key != "" {
		t.Fatal("expected session failure", err)
	}
	for _, source := range []string{"users WHERE admin=0", "workspaces", "invites WHERE used_by IS NOT NULL", "sessions"} {
		count(db, source, 0)
	}
	exec(db, "DROP TRIGGER fail_session")
	key, err := a.Register("tester", "test-secret", code)
	if err != nil {
		t.Fatal(err)
	}
	u, err := a.Resolve(key)
	if err != nil || !u.Demo {
		t.Fatal("missing demo session", err)
	}
	name, err := workspace.DatabaseName(u.MemberFolder(), true)
	if err != nil {
		t.Fatal(err)
	}
	demo, err := connect(name)
	if err != nil {
		t.Fatal(err)
	}
	defer demo.Close()
	exec(demo, "CREATE TRIGGER fail_snapshot BEFORE INSERT ON pmcc_position_days FOR EACH ROW BEGIN "+failure+"; END")
	m := newMemberStore(connect)
	defer m.Close()
	if _, err = m.Open(u); err == nil || !strings.Contains(err.Error(), "forced failure") {
		t.Fatal("expected snapshot failure", err)
	}
	expected := map[string]int{"demo_seed": 1, "trades": 12, "ibkr_close_accounts": 12, "ibkr_daily_nav": 24, "ibkr_cash_flow_periods": 1, "pmcc_position_days": 1}
	for table := range expected {
		count(demo, table, 0)
	}
	exec(demo, "DROP TRIGGER fail_snapshot")
	for i := 0; i < 2; i++ {
		s, err := m.Open(u)
		if err != nil {
			t.Fatal(err)
		}
		if cached, err := m.Open(u); err != nil || cached != s {
			t.Fatal("service cache", err)
		}
		for table, n := range expected {
			count(demo, table, n)
		}
		m.Close()
	}
}
