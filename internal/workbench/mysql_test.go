package workbench

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	accounts "huikan/internal/account"
	"huikan/internal/agent"
	authpolicy "huikan/internal/identity"
	"huikan/internal/migration"
	"huikan/internal/mysqlstore"
	"huikan/internal/workspace"
)

func disposableMySQL(t *testing.T) *mysqlstore.Store {
	if os.Getenv("HUIKAN_TEST_MYSQL") != "1" || os.Getenv("MYSQL_ADDR") == "" || os.Getenv("MYSQL_PASSWORD") == "" {
		t.Skip("requires disposable MySQL server")
	}
	t.Setenv("MYSQL_PREFIX", fmt.Sprintf("huikan_%x", time.Now().UnixNano()&0xffffffffff))
	dir := t.TempDir()
	t.Setenv("DB_PATH", dir+"/trades.db")
	t.Setenv("AUTH_DB_PATH", dir+"/system.db")
	t.Setenv("ADMIN_PASSWORD", "temporary-password")
	s, err := mysqlstore.New(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func TestMySQL(t *testing.T) {
	s := disposableMySQL(t)
	auth, err := testIdentityDB(s)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	a := authpolicy.Store{DB: auth}
	if _, err = a.Login("Dongyu", os.Getenv("ADMIN_PASSWORD")); err != nil {
		t.Fatal(err)
	}
	code, err := a.Invite()
	if err != nil {
		t.Fatal(err)
	}
	key, err := a.Register("tester", "test-password", code)
	if err != nil {
		t.Fatal(err)
	}
	u, err := a.Resolve(key)
	if err != nil || !u.Demo {
		t.Fatal(u, err)
	}
	m := newMemberStore(s.Workspace)
	defer m.Close()
	demo, err := m.Open(u)
	if err != nil {
		t.Fatal(err)
	}
	if err = workspace.SeedDemo(demo.db); err != nil {
		t.Fatal(err)
	}
	if err = a.Switch(u); err != nil {
		t.Fatal(err)
	}
	if err = a.Switch(u); err == nil {
		t.Fatal("stale switch")
	}
	u, err = a.Resolve(key)
	if err != nil || u.Demo {
		t.Fatal(u, err)
	}
	personal, err := m.Open(u)
	if err != nil {
		t.Fatal(err)
	}
	checkTradeCRUD(t, personal.db)
	db, err := s.Workspace("trades")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := service{db: db}
	if err = app.ingest().CloseInterruptedIBKRDirectRuns(); err != nil {
		t.Fatal(err)
	}
	if err = accounts.SaveNAV(context.Background(), app.db, []accounts.NAVPoint{{Account: "test", Currency: "USD", Date: "2026-01-01", NAV: 100}}); err != nil {
		t.Fatal(err)
	}
	checkIBKRBatchImport(t, db)
	for _, path := range []string{"/api/ibkr/sources", "/api/ibkr/runs", "/api/ibkr/coverage", "/api/risk", "/api/risk/budget?account=DEMO&currency=USD"} {
		r := serveAPI(t, demo, "GET", path, "")
		if r.Code != 200 {
			t.Errorf("%s: %d %s", path, r.Code, r.Body.String())
		}
	}
	in := agent.Input{Question: "测试 📈", Answer: "记录", Scope: &agent.Scope{Account: "test"}}
	for i := 0; i < 2; i++ {
		saved, err := app.assistant(1).Append(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		in.Thread = saved.Thread
	}
	history, err := app.assistant(1).History(context.Background(), in.Thread, 10)
	if err != nil || len(history) != 2 || history[0].Question != in.Question {
		t.Fatalf("agent history: %v %v", history, err)
	}
}

func TestMySQLMigration(t *testing.T) {
	s := disposableMySQL(t)
	path := os.Getenv("DB_PATH")
	system := os.Getenv("AUTH_DB_PATH")
	auth, err := openIdentity(system, path)
	if err != nil {
		t.Fatal(err)
	}
	a := authpolicy.Store{DB: auth}
	code, err := a.Invite()
	if err != nil {
		t.Fatal(err)
	}
	key, err := a.Register("member", "temporary-password", code)
	if err != nil {
		t.Fatal(err)
	}
	user, err := a.Resolve(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(filepath.Dir(path), "workspaces", user.MemberFolder())
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	personal := filepath.Join(dir, "personal.db")
	// Even rows that look like public prices cannot be trusted on migration.
	if _, err = auth.Exec("INSERT INTO signal_daily VALUES('SPY','2000-01-03',999,'Yahoo Finance',?)", quoteTime("2000-01-03").UnixMilli()); err != nil {
		t.Fatal(err)
	}
	// Legacy system databases have visits but no browser attribution.
	if _, err = auth.Exec("DROP TABLE guest_visit_visitors"); err != nil {
		t.Fatal(err)
	}
	if _, err = auth.Exec("INSERT INTO guest_events VALUES('legacy',1,1,1,0,'overview','direct','desktop')"); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{filepath.Join(dir, "demo.db"), personal} {
		source, err := openDatabase(file)
		if err != nil {
			t.Fatal(err)
		}
		if file == personal {
			_, err = source.Exec("CREATE TABLE unknown_legacy (id INTEGER)")
		} else {
			err = workspace.SeedDemo(source)
		}
		source.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	auth.Close()
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DROP TABLE ibkr_flex_config"); err != nil {
		t.Fatal(err)
	} // legacy SQLite predates Flex storage
	if _, err = db.Exec("DROP TABLE closing_notes"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO ibkr_import_history VALUES(0,'sync','{}'),(1,'upload','{}')"); err != nil {
		t.Fatal(err)
	}
	if err = workspace.SeedDemo(db); err != nil {
		t.Fatal(err)
	}
	db.Close()
	// The last database fails after system, administrator and demo rows have
	// been copied. Retrying without clearing any target proves all were rolled back.
	if err = migration.Copy(s, path, system); err == nil || !strings.Contains(err.Error(), "unknown_legacy") {
		t.Fatal("expected unknown legacy table", err)
	}
	source, err := openDatabase(personal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = source.Exec("DROP TABLE unknown_legacy"); err != nil {
		t.Fatal(err)
	}
	source.Close()
	if err = migration.Copy(s, path, system); err != nil {
		t.Fatal(err)
	}
	if err = migration.Copy(s, path, system); err == nil {
		t.Fatal("migration accepted nonempty target")
	}
	auth, err = s.System()
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	checkRowCount(t, auth, "signal_daily", 0)
	var events, visitors int
	if err = auth.QueryRow("SELECT (SELECT COUNT(*) FROM guest_events), (SELECT COUNT(*) FROM guest_visit_visitors)").Scan(&events, &visitors); err != nil || events != 1 || visitors != 0 {
		t.Fatal("unexpected migrated visits", events, visitors, err)
	}
	restored, err := (authpolicy.Store{DB: auth}).Resolve(key)
	if err != nil || restored.MemberFolder() != user.MemberFolder() {
		t.Fatal("member session lost", err)
	}
	for _, demo := range []bool{true, false} {
		name, err := workspace.DatabaseName(user.MemberFolder(), demo)
		if err != nil {
			t.Fatal(err)
		}
		target, err := s.Workspace(name)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		err = target.QueryRow("SELECT COUNT(*) FROM trades").Scan(&n)
		target.Close()
		if err != nil || demo && n != 12 || !demo && n != 0 {
			t.Fatal(name, n, err)
		}
	}
	dest, err := s.Workspace("trades")
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	var n int
	if err = dest.QueryRow("SELECT COUNT(*) FROM ibkr_flex_config").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err = dest.QueryRow("SELECT COUNT(*) FROM closing_notes").Scan(&n); err != nil || n != 0 {
		t.Fatal("unexpected migrated closing notes", n, err)
	}
	if err = dest.QueryRow("SELECT COUNT(*) FROM ibkr_import_history WHERE id IN (0,1)").Scan(&n); err != nil || n != 2 {
		t.Fatalf("legacy history: %d %v", n, err)
	}
}

func TestMySQLIngestion(t *testing.T) {
	store := disposableMySQL(t)
	checks := []struct {
		name  string
		check func(*testing.T, *sql.DB)
	}{
		{"archive", checkRefreshRecovery},
		{"backfill", func(t *testing.T, db *sql.DB) {
			gap, err := store.Workspace("gap")
			if err != nil {
				t.Fatal(err)
			}
			defer gap.Close()
			checkTradeBackfill(t, db, gap)
		}},
		{"resume", checkRefreshHistory},
		{"interrupted", checkInterruptedRuns},
	}
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			db, err := store.Workspace(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			tc.check(t, db)
		})
	}
}

func testIdentityDB(s *mysqlstore.Store) (*sql.DB, error) {
	db, err := s.System()
	if err != nil {
		return nil, err
	}
	err = (authpolicy.Store{DB: db}).Bootstrap(func() (string, error) { return os.Getenv("ADMIN_PASSWORD"), nil })
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func TestMySQLFlexSchema(t *testing.T) {
	s := disposableMySQL(t)
	for i := 0; i < 3; i++ {
		db, err := s.Workspace("trades")
		if err != nil {
			t.Fatal(err)
		}
		var count int
		if err = db.QueryRow("SELECT COUNT(*) FROM ibkr_flex_config").Scan(&count); err != nil || count != 0 {
			t.Fatal(count, err)
		}
		if i == 0 {
			if _, err = db.Exec("DROP TABLE ibkr_flex_config"); err != nil {
				t.Fatal(err)
			}
		}
		db.Close()
	}
}

func TestMySQLScheduleUpgrade(t *testing.T) {
	s := disposableMySQL(t)
	for i := 0; i < 3; i++ {
		sys, err := s.System()
		if err != nil {
			t.Fatal(err)
		}
		db, err := s.Workspace("trades")
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"ibkr_schedule_index", "ibkr_sync_work", "ibkr_sync_receipts", "ibkr_sync_plans"} {
			dst := db
			if table == "ibkr_schedule_index" {
				dst = sys
			}
			checkRowCount(t, dst, table, 0)
			if i == 0 {
				if _, err = dst.Exec("DROP TABLE " + table); err != nil {
					t.Fatal(err)
				}
			}
		}
		if i == 0 {
			if _, err = db.Exec("INSERT INTO ibkr_sync_attempts VALUES ('test',1,'refresh','2025-09-09','{}')"); err != nil {
				t.Fatal(err)
			}
		}
		checkRowCount(t, db, "ibkr_sync_attempts", 1)
		db.Close()
		sys.Close()
	}
}
