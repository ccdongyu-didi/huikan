package workspace

import (
	"database/sql"
	"strings"
	"testing"

	"huikan/internal/identity"
)

func TestDatabaseName(t *testing.T) {
	folder := strings.Repeat("ab", 16)
	for _, bad := range []string{"", "1", "trades", "../" + folder, folder + "0", strings.ToUpper(folder)} {
		if _, err := DatabaseName(bad, true); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for demo, suffix := range map[bool]string{true: "_demo", false: "_personal"} {
		if name, err := DatabaseName(folder, demo); err != nil || name != "w_"+folder+suffix {
			t.Error(name, err)
		}
	}
}

func TestUnboundSessionCannotOpen(t *testing.T) {
	store := New(func(string) (*sql.DB, error) { t.Fatal("unexpected database access"); return nil, nil }, func(db *sql.DB, _ bool, _ string) (*sql.DB, error) { return db, nil })
	for _, u := range []identity.Session{{}, {ID: 1, Admin: true, Available: true}, {ID: 2, Demo: true, Available: true}} {
		if _, err := store.Open(u); err == nil {
			t.Error("accepted session without a server-side folder")
		}
	}
}
