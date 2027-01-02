package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"huikan/internal/mysqlstore"
)

func TestScheduleRestoreInterrupted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "schedule.state")
	t.Setenv("HUIKAN_RESTORE_STATE", path)
	if epoch, e := restoreEpoch(); e != nil || epoch != "" {
		t.Fatal(epoch, e)
	}
	if BeginRestore("bad") == nil {
		t.Fatal("invalid space")
	}
	if e := BeginRestore("all"); e != nil {
		t.Fatal(e)
	}
	if _, e := restoreEpoch(); e == nil || BeginRestore("trades") == nil {
		t.Fatal("unexpected resume")
	}
	if err := os.WriteFile(path, []byte("interrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := restoreEpoch(); e == nil {
		t.Fatal("unexpected startup")
	}
}

func TestMySQLScheduleRestore(t *testing.T) {
	if os.Getenv("HUIKAN_TEST_MYSQL") != "1" || os.Getenv("MYSQL_PASSWORD") == "" || os.Getenv("MYSQL_ADDR") == "" {
		t.Skip("requires disposable MySQL")
	}
	t.Setenv("MYSQL_PREFIX", "sync_"+time.Now().Format("150405000000"))
	t.Setenv("HUIKAN_RESTORE_STATE", filepath.Join(t.TempDir(), "state"))
	s, e := mysqlstore.New(os.Getenv)
	if e != nil {
		t.Fatal(e)
	}
	db, e := s.System()
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(username,password,admin) VALUES ('dongyu','fixture',1),('member','fixture',0)")
	exec("INSERT INTO ibkr_schedule_index VALUES ('trades',1,'old','r',1),('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',2,'other','s',1)")
	for _, space := range []string{"trades", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "all"} {
		before, err := restoreEpoch()
		if err != nil {
			t.Fatal(err)
		}
		if err = BeginRestore(space); err != nil {
			t.Fatal(err)
		}
		exec("UPDATE ibkr_schedule_index SET grant_id='old',due_at=1")
		exec("CREATE TRIGGER stop_reset BEFORE UPDATE ON ibkr_schedule_index FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
		if FinishRestore() == nil {
			t.Fatal("unexpected successful reset")
		}
		if _, e := restoreEpoch(); e == nil {
			t.Fatal("startup despite failed reset")
		}
		exec("DROP TRIGGER stop_reset")
		if err = FinishRestore(); err != nil {
			t.Fatal(err)
		}
		after, e := restoreEpoch()
		if e != nil || before == after {
			t.Fatal("stale confirmation after restore")
		}
		var got int
		if e = db.QueryRow("SELECT COUNT(*) FROM ibkr_schedule_index WHERE grant_id<>''").Scan(&got); e != nil {
			t.Fatal(e)
		}
		if space == "all" && got != 0 || space != "all" && got != 1 {
			t.Fatal(space, got)
		}
	}
}
