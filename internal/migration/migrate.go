// Package migration copies a stopped SQLite installation to empty MySQL databases.
package migration

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"huikan/internal/mysqlstore"
	"huikan/internal/workspace"
	_ "modernc.org/sqlite"
)

type legacySource struct{ path, suffix string }

func openLegacy(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro"}
	// A checkpointed WAL database may have no shared-memory file. Only
	// use immutable for stopped databases with no WAL left to replay.
	if _, err = os.Stat(abs + "-wal"); os.IsNotExist(err) {
		u.RawQuery += "&immutable=1"
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func Copy(s *mysqlstore.Store, trades, identityPath string) error {
	identity, err := openLegacy(identityPath)
	if err != nil {
		return err
	}
	defer identity.Close()
	var admins int
	if err = identity.QueryRow("SELECT COUNT(*) FROM users WHERE admin=1 AND enabled=1 AND username='dongyu'").Scan(&admins); err != nil {
		return err
	}
	if admins != 1 {
		return errors.New("旧身份库缺少有效管理员")
	}
	sources := []legacySource{{identityPath, "system"}, {trades, "trades"}}
	rows, err := identity.Query("SELECT folder FROM workspaces")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var folder string
		if err = rows.Scan(&folder); err != nil {
			return err
		}
		for _, kind := range []string{"demo", "personal"} {
			name, e := workspace.DatabaseName(folder, kind == "demo")
			if e != nil {
				return errors.New("旧工作空间标识无效")
			}
			path := filepath.Join(filepath.Dir(trades), "workspaces", folder, kind+".db")
			if _, err = os.Stat(path); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return err
			}
			sources = append(sources, legacySource{path, name})
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	// MySQL commits DDL implicitly. Prepare every target before opening the
	// single transaction spanning all databases on this server.
	db, err := s.System()
	if err != nil {
		return err
	}
	defer db.Close()
	for _, src := range sources[1:] {
		target, err := s.Workspace(src.suffix)
		if err != nil {
			return err
		}
		target.Close()
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Legacy import history can contain an explicit primary key of zero.
	if _, err = tx.Exec("SET SESSION sql_mode=CONCAT_WS(',',@@SESSION.sql_mode,'NO_AUTO_VALUE_ON_ZERO','STRICT_ALL_TABLES')"); err != nil {
		return err
	}
	total := 0
	for _, src := range sources {
		name, err := s.DatabaseName(src.suffix)
		if err != nil {
			return err
		}
		n, err := src.copyTo(tx, name)
		if err != nil {
			return fmt.Errorf("迁移 %s: %w", src.path, err)
		}
		total += n
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	log.Printf("已迁移并核对 %d 个数据库，共 %d 行", len(sources), total)
	return nil
}

func (src legacySource) copyTo(tx *sql.Tx, name string) (int, error) {
	db, err := openLegacy(src.path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	tables, err := db.Query("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'")
	if err != nil {
		return 0, err
	}
	defer tables.Close()
	found := map[string]bool{}
	for tables.Next() {
		var t string
		if err = tables.Scan(&t); err != nil {
			return 0, err
		}
		found[t] = true
	}
	if err = tables.Err(); err != nil {
		return 0, err
	}
	if src.suffix != "system" && !found["trades"] {
		return 0, errors.New("缺少 trades 表")
	}
	total := 0
	// Follow the foreign-key order in the application DDL.
	for _, table := range mysqlstore.Tables(src.suffix == "system") {
		dst := "`" + name + "`.`" + table + "`"
		var count int
		if err = tx.QueryRow("SELECT COUNT(*) FROM " + dst).Scan(&count); err != nil {
			return 0, err
		}
		if count != 0 {
			return 0, fmt.Errorf("目标表 %s 非空，已取消", dst)
		}
		if !found[table] {
			continue
		}
		delete(found, table)
		// Rebuild public prices from their providers, never from a legacy installation.
		// Offline copies also cannot grant permission to run a broker query.
		if table == "ibkr_schedule_index" || table == "signal_daily" {
			continue
		}
		n, err := copyRows(db, tx, table, dst)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", table, err)
		}
		if err = tx.QueryRow("SELECT COUNT(*) FROM " + dst).Scan(&count); err != nil {
			return 0, err
		}
		if count != n {
			return 0, fmt.Errorf("%s 行数不符", table)
		}
		total += n
	}
	for table := range found {
		return 0, fmt.Errorf("未识别的旧表 %s", table)
	}
	return total, nil
}
func copyRows(db *sql.DB, tx *sql.Tx, table, dst string) (int, error) {
	rows, err := db.Query("SELECT * FROM `" + table + "` ORDER BY rowid")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	values := make([]any, len(columns))
	ptrs := make([]any, len(columns))
	for i, c := range columns {
		columns[i] = "`" + strings.ReplaceAll(c, "`", "``") + "`"
		ptrs[i] = &values[i]
	}
	stmt, err := tx.Prepare("INSERT INTO " + dst + " (" + strings.Join(columns, ",") + ") VALUES (" + strings.Repeat("?,", len(columns)-1) + "?)")
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	n := 0
	for rows.Next() {
		if err = rows.Scan(ptrs...); err != nil {
			return 0, err
		}
		if _, err = stmt.Exec(values...); err != nil {
			return 0, err
		}
		n++
	}
	return n, rows.Err()
}
