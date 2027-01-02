// Package mysqlstore owns MySQL connections and executes the embedded schema.
package mysqlstore

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

//go:embed mysql_system.sql
var systemDDL string

//go:embed mysql_trades.sql
var tradesDDL string

type Store struct {
	config *mysql.Config
	prefix string
}

func New(value func(string) string) (*Store, error) {
	cfg := mysql.NewConfig()
	cfg.Net = "tcp"
	cfg.Addr = value("MYSQL_ADDR")
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:13306"
	}
	cfg.User = value("MYSQL_USER")
	if cfg.User == "" {
		cfg.User = "huikan"
	}
	cfg.Passwd = value("MYSQL_PASSWORD")
	if cfg.Passwd == "" {
		return nil, errors.New("请在环境或 data/mysql.env 设置 MYSQL_PASSWORD")
	}
	cfg.TLSConfig = value("MYSQL_TLS")
	cfg.Timeout = 5 * time.Second
	cfg.Collation = "utf8mb4_0900_bin"
	prefix := value("MYSQL_PREFIX")
	if prefix == "" {
		prefix = "huikan"
	}
	if !regexp.MustCompile("^[a-z][a-z0-9_]{0,18}$").MatchString(prefix) {
		return nil, errors.New("MYSQL_PREFIX 仅允许小写字母开头的 1–19 位小写字母、数字或下划线")
	}
	return &Store{cfg, prefix + "_"}, nil
}

func (s *Store) connect(name string) (*sql.DB, error) {
	cfg := s.config.Clone()
	cfg.ClientFoundRows = name == s.prefix+"system"
	cfg.DBName = name
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(4 * time.Minute)
	return db, nil
}

func (s *Store) prepare(suffix, ddl string) (*sql.DB, error) {
	name, err := s.DatabaseName(suffix)
	if err != nil {
		return nil, err
	}
	server, err := s.connect("")
	if err != nil {
		return nil, err
	}
	defer server.Close()
	if _, err = server.Exec("CREATE DATABASE IF NOT EXISTS `" + name + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin"); err != nil {
		return nil, fmt.Errorf("创建 MySQL 库 %s: %w", name, err)
	}
	db, err := s.connect(name)
	if err != nil {
		return nil, err
	}
	return install(db, name, ddl)
}

// install runs only DDL. Offline migration still needs all destination tables empty.
func install(db *sql.DB, name, ddl string) (*sql.DB, error) {
	for _, statement := range strings.Split(ddl, ";") {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if _, err := db.Exec(statement); err != nil {
			db.Close()
			return nil, fmt.Errorf("初始化 %s: %w", name, err)
		}
	}
	if ddl == tradesDDL {
		if err := ensureTradeIndexes(db); err != nil {
			db.Close()
			return nil, fmt.Errorf("升级 %s 的平仓查询索引: %w", name, err)
		}
	}
	return db, nil
}

// CREATE TABLE IF NOT EXISTS does not upgrade existing workspaces. A second
// process may finish the same DDL between discovery and creation. Verify its
// result, including column order, before accepting a duplicate index name.
func ensureTradeIndexes(db *sql.DB) error {
	for _, index := range []struct{ name, columns string }{
		{"trades_review_date", "trade_date,ibkr_close_id"},
		{"trades_review_closing", "ibkr_close_id"},
	} {
		for attempt := 0; attempt < 2; attempt++ {
			var columns string
			if err := db.QueryRow(`SELECT COALESCE(GROUP_CONCAT(COLUMN_NAME ORDER BY SEQ_IN_INDEX),'')
 FROM information_schema.STATISTICS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='trades' AND INDEX_NAME=?`, index.name).Scan(&columns); err != nil {
				return err
			}
			if columns == index.columns {
				break
			}
			if columns != "" || attempt > 0 {
				return fmt.Errorf("索引 %s 与预期结构不符", index.name)
			}
			var err error
			if index.name == "trades_review_date" {
				_, err = db.Exec("CREATE INDEX trades_review_date ON trades (trade_date,ibkr_close_id)")
			} else {
				_, err = db.Exec("CREATE INDEX trades_review_closing ON trades (ibkr_close_id)")
			}
			var mysqlErr *mysql.MySQLError
			if errors.As(err, &mysqlErr) && mysqlErr.Number == 1142 {
				// The default Compose grants omit INDEX. Only these two optional
				// query indexes may be absent. All other DDL is mandatory.
				log.Printf("当前 MySQL 账号无权补建 %s，已沿用原查询计划，平仓查询可能较慢", index.name)
				break
			}
			if err != nil && (mysqlErr == nil || mysqlErr.Number != 1061) {
				return err
			}
		}
	}
	return nil
}

func (s *Store) System() (*sql.DB, error) { return s.prepare("system", systemDDL) }

// PublicMarket keeps backfill transactions off the authentication pool.
// System installs the schema first, also for existing deployments.
func (s *Store) PublicMarket() (*sql.DB, error) { return s.connect(s.prefix + "system") }

// Analytics uses a separate, bounded pool after System has installed its schema.
func (s *Store) Analytics() (*sql.DB, error) {
	db, err := s.connect(s.prefix + "system")
	if err == nil {
		db.SetMaxOpenConns(2)
	}
	return db, err
}

func (s *Store) Workspace(suffix string) (*sql.DB, error) {
	if suffix == "system" {
		return nil, errors.New("系统库不能用作业务库")
	}
	return s.prepare(suffix, tradesDDL)
}

// ExistingWorkspace never creates a database for a stale scheduler entry.
func (s *Store) ExistingWorkspace(suffix string) (*sql.DB, error) {
	name, err := s.DatabaseName(suffix)
	if err != nil || !strings.HasSuffix(suffix, "_personal") {
		return nil, errors.New("invalid personal database")
	}
	db, err := s.connect(name)
	if err != nil {
		return nil, err
	}
	if err = db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return install(db, name, tradesDDL)
}

var validSuffix = regexp.MustCompile("^[a-z][a-z0-9_]*$")

func (s *Store) DatabaseName(suffix string) (string, error) {
	if !validSuffix.MatchString(suffix) || len(s.prefix)+len(suffix) > 64 {
		return "", errors.New("无效的 MySQL 库名")
	}
	return s.prefix + suffix, nil
}

var ddlTable = regexp.MustCompile("CREATE TABLE IF NOT EXISTS ([a-z_0-9]+)")

// Tables returns the creation order for offline copies, including foreign keys.
func Tables(system bool) []string {
	ddl := tradesDDL
	if system {
		ddl = systemDDL
	}
	var names []string
	for _, match := range ddlTable.FindAllStringSubmatch(ddl, -1) {
		names = append(names, match[1])
	}
	return names
}
