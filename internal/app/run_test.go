package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"huikan/internal/mysqlstore"
)

func TestLegacyPaths(t *testing.T) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "custom.db"))
	t.Setenv("AUTH_DB_PATH", "")
	if legacyIdentity() != filepath.Join(filepath.Dir(legacyTrades()), "system.db") {
		t.Fatal("identity path must follow trades")
	}
	t.Setenv("AUTH_DB_PATH", "explicit.db")
	if legacyIdentity() != "explicit.db" {
		t.Fatal("ignored identity override")
	}
}

func TestMySQLStartup(t *testing.T) {
	if os.Getenv("HUIKAN_TEST_MYSQL") != "1" || os.Getenv("MYSQL_ADDR") == "" || os.Getenv("MYSQL_PASSWORD") == "" {
		t.Skip("requires disposable MySQL server")
	}
	t.Setenv("MYSQL_PREFIX", fmt.Sprintf("startup_%x", time.Now().UnixNano()&0xffffffffff))
	t.Setenv("ADMIN_PASSWORD", "temporary-password")
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "legacy.db"))
	t.Setenv("AUTH_DB_PATH", "")
	s, err := mysqlstore.New(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{legacyIdentity(), legacyTrades()} {
		if err = os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if db, err := openIdentity(s); err == nil || !strings.Contains(err.Error(), "migrate-sqlite") {
			if db != nil {
				db.Close()
			}
			t.Fatal("missing legacy guard", err)
		}
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	db, err := openIdentity(s)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	t.Setenv("ADMIN_PASSWORD", "")
	db, err = openIdentity(s)
	if err != nil {
		t.Fatal("reopening must not require an initial password", err)
	}
	db.Close()
}
