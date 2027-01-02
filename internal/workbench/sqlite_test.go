package workbench

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"modernc.org/sqlite"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	authpolicy "huikan/internal/identity"
)

// Keep isolated file fixtures for the existing unit suite. Production uses MySQL.
type fixtureDriver struct{ sqlite.Driver }
type fixtureConn struct{ driver.Conn }

func fixtureWorkspace(dir string) func(string) (*sql.DB, error) {
	return func(name string) (*sql.DB, error) { return openDatabase(filepath.Join(dir, name+".db")) }
}
func init() { sql.Register("fixture", fixtureDriver{}) }
func (d fixtureDriver) Open(name string) (driver.Conn, error) {
	c, e := d.Driver.Open(name)
	if e != nil {
		return nil, e
	}
	return fixtureConn{c}, nil
}

var fixtureDialect = strings.NewReplacer(
	" FOR UPDATE", "",
	"ON DUPLICATE KEY UPDATE scope_key=scope_key", "ON CONFLICT DO NOTHING",
	"DELETE FROM guest_visit_visitors WHERE expires_ms <= ? LIMIT 1000", "DELETE FROM guest_visit_visitors WHERE rowid IN (SELECT rowid FROM guest_visit_visitors WHERE expires_ms <= ? LIMIT 1000)",
	"ON DUPLICATE KEY UPDATE visit_key=visit_key", "ON CONFLICT DO NOTHING",
	"DELETE FROM guest_events WHERE occurred_ms < ? LIMIT 1000", "DELETE FROM guest_events WHERE rowid IN (SELECT rowid FROM guest_events WHERE occurred_ms < ? LIMIT 1000)",
	"ON DUPLICATE KEY UPDATE seq=seq", "ON CONFLICT DO NOTHING",
	"AS incoming ON DUPLICATE KEY UPDATE", "ON CONFLICT DO UPDATE SET", "incoming.", "excluded.",
	"ON DUPLICATE KEY UPDATE id=id", "ON CONFLICT DO NOTHING",
	"ON DUPLICATE KEY UPDATE close_id=close_id", "ON CONFLICT DO NOTHING",
	"ON DUPLICATE KEY UPDATE open_id=open_id", "ON CONFLICT DO NOTHING",
	"ON DUPLICATE KEY UPDATE version=version", "ON CONFLICT DO NOTHING",
	"ON DUPLICATE KEY UPDATE account=account", "ON CONFLICT DO NOTHING",
)

func (c fixtureConn) Prepare(q string) (driver.Stmt, error) {
	return c.Conn.Prepare(fixtureDialect.Replace(q))
}
func (c fixtureConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, fixtureDialect.Replace(q), args)
}
func (c fixtureConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, fixtureDialect.Replace(q), args)
}
func openDatabase(path string) (*sql.DB, error) {
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absolutePath), 0o700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	dsn := url.URL{Scheme: "file", Path: absolutePath}
	query := dsn.Query()
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "journal_mode(WAL)")
	dsn.RawQuery = query.Encode()

	db, err := sql.Open("fixture", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open SQLite: %w", err)
	}
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect to SQLite: %w", err)
	}
	const schema = `CREATE TABLE IF NOT EXISTS demo_seed(version INTEGER PRIMARY KEY);
		CREATE TABLE IF NOT EXISTS market_closes (
			symbol TEXT NOT NULL, session TEXT NOT NULL,
			close REAL NOT NULL CHECK(close>0), source TEXT NOT NULL,
			PRIMARY KEY(symbol,session)
		);
		CREATE TABLE IF NOT EXISTS risk_budgets (
            account TEXT NOT NULL, currency TEXT NOT NULL CHECK(currency='USD'),
            floor_cents INTEGER NOT NULL CHECK(floor_cents >= 0),
            PRIMARY KEY(account,currency)
        );
CREATE TABLE IF NOT EXISTS review_group_state (
    scope_key TEXT PRIMARY KEY,
    revision INTEGER NOT NULL DEFAULT 0,
    detail TEXT NOT NULL DEFAULT ('')
);

CREATE TABLE IF NOT EXISTS review_groups (
    id TEXT PRIMARY KEY,
    trade_date TEXT NOT NULL,
    account TEXT NOT NULL,
    status TEXT NOT NULL,
    name TEXT NOT NULL,
    note TEXT NOT NULL,
    rating TEXT NOT NULL,
    tags_json TEXT NOT NULL,
    review_version INTEGER NOT NULL,
    updated_at TEXT NOT NULL,
    closed_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS review_group_members (
    is_closing INTEGER NOT NULL,
    ref_id TEXT NOT NULL,
    trade_date TEXT NOT NULL,
    account TEXT NOT NULL,
    group_id TEXT,
    PRIMARY KEY (is_closing,ref_id),
    FOREIGN KEY (group_id) REFERENCES review_groups(id)
);

CREATE TABLE IF NOT EXISTS review_group_pending (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    original_date TEXT NOT NULL,
    target_date TEXT NOT NULL,
    original_ref TEXT NOT NULL,
    candidate_ref TEXT NOT NULL,
    group_id TEXT NOT NULL,
    phase TEXT NOT NULL,
    masked_row TEXT,
    masked_version INTEGER,
    details TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS review_pending_mask ON review_group_pending(masked_row,masked_version);
CREATE INDEX IF NOT EXISTS review_member_group ON review_group_members(group_id);
CREATE TABLE IF NOT EXISTS trade_tags (
    is_closing INTEGER NOT NULL,
    ref_id VARCHAR(191) NOT NULL,
    tags_json LONGTEXT NOT NULL,
    PRIMARY KEY (is_closing, ref_id)
);

CREATE TABLE IF NOT EXISTS closing_notes (
    ref_id VARCHAR(191) PRIMARY KEY NOT NULL,
    review_note TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS trade_ratings (
    is_closing INTEGER NOT NULL,
    ref_id VARCHAR(191) NOT NULL,
    rating VARCHAR(1) NOT NULL CHECK (rating IN ('A','B','C')),
    PRIMARY KEY (is_closing, ref_id)
);
        CREATE TABLE IF NOT EXISTS trades (
			id TEXT PRIMARY KEY NOT NULL,
			asset TEXT NOT NULL,
			market TEXT NOT NULL,
			side TEXT NOT NULL CHECK (side IN ('long', 'short')),
			trade_date TEXT NOT NULL,
			entry REAL NOT NULL CHECK (entry > 0),
			exit REAL NOT NULL CHECK (exit >= 0),
			quantity REAL NOT NULL CHECK (quantity > 0),
			fees REAL NOT NULL CHECK (fees >= 0),
			note TEXT NOT NULL DEFAULT '',
			option_type TEXT NOT NULL DEFAULT '',
			strike REAL NOT NULL DEFAULT 0,
			expiration TEXT NOT NULL DEFAULT '',
			multiplier REAL NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	if err := addMissingOptionColumns(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate option columns: %w", err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS ibkr_closings (
		id TEXT PRIMARY KEY NOT NULL,
		fingerprint TEXT NOT NULL
	)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("create IBKR import table: %w", err)
	}
	if _, err := db.ExecContext(ctx, ibkrCloseAccountSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create IBKR close account table: %w", err)
	}
	if _, err := db.ExecContext(ctx, ibkrSyncStatusSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create IBKR sync status table: %w", err)
	}
	if _, err := db.ExecContext(ctx, ibkrImportHistorySchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create IBKR import history table: %w", err)
	}
	if _, err := db.ExecContext(ctx, ibkrNAVSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create IBKR NAV table: %w", err)
	}
	if _, err := db.ExecContext(ctx, ibkrCashFlowSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create IBKR cash flow tables: %w", err)
	}
	if _, err := db.ExecContext(ctx, ibkrNAVBackfillSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create IBKR NAV backfill table: %w", err)
	}
	if _, err := db.ExecContext(ctx, ibkrTradeBackfillSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create IBKR trade backfill tables: %w", err)
	}
	if _, err := db.ExecContext(ctx, ibkrImportActivitySchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create IBKR activity table: %w", err)
	}
	if _, err := db.ExecContext(ctx, ibkrFlexSchema+";"+ibkrRefreshSchema+";"+ibkrSyncRunsSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create IBKR increment table: %w", err)
	}
	if _, err := db.ExecContext(ctx, pmccSchema+pmccPositionSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create PMCC tables: %w", err)
	}
	if _, err := db.ExecContext(ctx, agentSchema); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, leapsSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create LEAPS data table: %w", err)
	}
	if err := initializeReview(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func addMissingOptionColumns(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info(trades)")
	if err != nil {
		return err
	}
	columns := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	migrations := []struct {
		name        string
		declaration string
	}{
		{name: "option_type", declaration: "option_type TEXT NOT NULL DEFAULT ''"},
		{name: "strike", declaration: "strike REAL NOT NULL DEFAULT 0"},
		{name: "expiration", declaration: "expiration TEXT NOT NULL DEFAULT ''"},
		{name: "multiplier", declaration: "multiplier REAL NOT NULL DEFAULT 1"},
		{name: "fee_rebate", declaration: "fee_rebate REAL NOT NULL DEFAULT 0"},
		{name: "ibkr_realized", declaration: "ibkr_realized REAL"},
		{name: "open_date", declaration: "open_date TEXT NOT NULL DEFAULT ''"},
		{name: "opened_at", declaration: "opened_at TEXT NOT NULL DEFAULT ''"},
		{name: "ibkr_open_id", declaration: "ibkr_open_id TEXT NOT NULL DEFAULT ''"},
		{name: "ibkr_close_id", declaration: "ibkr_close_id TEXT NOT NULL DEFAULT ''"},
	}
	for _, migration := range migrations {
		if columns[migration.name] {
			continue
		}
		if _, err := db.ExecContext(ctx, "ALTER TABLE trades ADD COLUMN "+migration.declaration); err != nil {
			return err
		}
	}
	return nil
}

func openIdentity(path, tradePath string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	trade, err := filepath.Abs(tradePath)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		return nil, err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return nil, err
	}
	other, _ := filepath.EvalSymlinks(filepath.Dir(trade))
	if strings.EqualFold(abs, trade) || strings.EqualFold(filepath.Join(dir, filepath.Base(abs)), filepath.Join(other, filepath.Base(trade))) {
		return nil, errors.New("身份库与交易库不能使用相同路径")
	}
	info, err := os.Stat(abs)
	fresh := os.IsNotExist(err)
	var password string
	if fresh {
		password = os.Getenv("ADMIN_PASSWORD")
		if !authpolicy.ValidPassword(password) {
			return nil, errors.New("首次启动请在 data/huikan.env 或环境中设置 ADMIN_PASSWORD（8–64 个字符）")
		}
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		f.Close()
	} else if err != nil {
		return nil, err
	}
	if t, e := os.Stat(trade); e == nil && info != nil && os.SameFile(t, info) {
		return nil, errors.New("身份库与交易库不能共用文件")
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=rw&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("fixture", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if fresh {
		if _, err = db.Exec(authSchema); err == nil {
			err = (authpolicy.Store{DB: db}).Bootstrap(func() (string, error) { return password, nil })
		}
	}
	var ok int
	if err == nil {
		err = db.QueryRow("SELECT 1 FROM users WHERE admin=1 AND enabled=1 AND username='dongyu' AND (SELECT user_version FROM pragma_user_version)=1").Scan(&ok)
	}
	if err == nil {
		_, err = db.Exec(memberSchema)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("身份库异常或缺少管理员，请检查备份: %w", err)
	}
	return db, nil
}

const ibkrFlexSchema = `CREATE TABLE IF NOT EXISTS ibkr_flex_config (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    revision INTEGER NOT NULL CHECK (revision > 0),
    state VARCHAR(20) NOT NULL,
    format_version INT NOT NULL,
    key_id VARCHAR(64),
    nonce BLOB,
    ciphertext BLOB,
    verified INT NOT NULL DEFAULT 0,
    updated_at VARCHAR(40) NOT NULL
)`

const ibkrSyncRunsSchema = `CREATE TABLE IF NOT EXISTS ibkr_sync_receipts (
    kind VARCHAR(24) PRIMARY KEY,
    payload LONGTEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS ibkr_sync_plans (
    grant_id VARCHAR(64) PRIMARY KEY,
    revoked BIGINT NOT NULL DEFAULT 0,
    payload LONGTEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS ibkr_sync_work (
    grant_id VARCHAR(64) NOT NULL,
    kind VARCHAR(24) NOT NULL,
    payload LONGTEXT NOT NULL,
    PRIMARY KEY (grant_id, kind),
    FOREIGN KEY (grant_id) REFERENCES ibkr_sync_plans(grant_id)
);
CREATE TABLE IF NOT EXISTS ibkr_sync_attempts (
	run_id TEXT NOT NULL,
	attempt INTEGER NOT NULL,
	kind TEXT NOT NULL,
	started_at TEXT NOT NULL,
	payload TEXT NOT NULL,
	PRIMARY KEY (run_id, attempt)
);
CREATE INDEX IF NOT EXISTS ibkr_sync_attempt_dates ON ibkr_sync_attempts (started_at);`

const pmccPositionSchema = `
CREATE TABLE IF NOT EXISTS pmcc_position_days (
	account TEXT NOT NULL,
	report_date TEXT NOT NULL,
	payload TEXT NOT NULL,
	PRIMARY KEY (account, report_date)
);
CREATE TABLE IF NOT EXISTS pmcc_settlements (
	id TEXT PRIMARY KEY NOT NULL,
	payload TEXT NOT NULL
);`

const ibkrTradeBackfillSchema = `
CREATE TABLE IF NOT EXISTS ibkr_trade_backfill (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	config_key TEXT NOT NULL,
	payload TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS ibkr_trade_executions (
	config_key TEXT NOT NULL,
	account TEXT NOT NULL,
	trade_id TEXT NOT NULL,
	trade_date TEXT NOT NULL,
	payload TEXT NOT NULL,
	PRIMARY KEY (config_key, account, trade_id)
);
CREATE INDEX IF NOT EXISTS ibkr_trade_execution_dates ON ibkr_trade_executions (config_key, trade_date);
CREATE TABLE IF NOT EXISTS ibkr_trade_execution_refs (
    config_key TEXT NOT NULL,
    account TEXT NOT NULL,
    close_key TEXT NOT NULL,
    trade_id TEXT NOT NULL,
    PRIMARY KEY (config_key,account,close_key),
    UNIQUE (config_key,account,trade_id),
    FOREIGN KEY (config_key,account,trade_id)
        REFERENCES ibkr_trade_executions(config_key,account,trade_id) ON DELETE CASCADE
);
`

const ibkrRefreshSchema = `CREATE TABLE IF NOT EXISTS ibkr_refresh (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	payload TEXT NOT NULL
)`

const ibkrCloseAccountSchema = `CREATE TABLE IF NOT EXISTS ibkr_close_accounts (
	close_id TEXT PRIMARY KEY,
	account TEXT NOT NULL
)`

const memberSchema = `
CREATE TABLE IF NOT EXISTS signal_daily (
 symbol TEXT NOT NULL CHECK (symbol IN ('SPY','VIX')), session TEXT NOT NULL,
 close REAL NOT NULL CHECK (close>0), source TEXT NOT NULL, acquired_ms INTEGER NOT NULL,
 PRIMARY KEY(symbol,session)
);
CREATE TABLE IF NOT EXISTS guest_events (
 visit_key TEXT NOT NULL, seq INTEGER NOT NULL, occurred_ms INTEGER NOT NULL, received_ms INTEGER NOT NULL,
 active_ms INTEGER NOT NULL, action_code TEXT NOT NULL, source_code TEXT NOT NULL, device TEXT NOT NULL,
 PRIMARY KEY (visit_key,seq)
);
CREATE INDEX IF NOT EXISTS guest_events_time ON guest_events(occurred_ms);
CREATE TABLE IF NOT EXISTS guest_visit_visitors (
 visit_key TEXT PRIMARY KEY, visitor_key TEXT, expires_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS guest_visit_visitors_expiry ON guest_visit_visitors(expires_ms);
CREATE TABLE IF NOT EXISTS workspaces (
 owner INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 folder TEXT NOT NULL UNIQUE DEFAULT (lower(hex(randomblob(16)))),
 demo INTEGER NOT NULL DEFAULT 1 CHECK(demo IN (0,1))
);
CREATE TABLE IF NOT EXISTS ibkr_schedule_index (
    space_key VARCHAR(64) PRIMARY KEY,
    owner BIGINT NOT NULL,
    grant_id VARCHAR(64) NOT NULL,
    revision CHAR(32) NOT NULL,
    due_at BIGINT NOT NULL,

    FOREIGN KEY (owner) REFERENCES users(id) ON DELETE CASCADE
);
INSERT INTO workspaces(owner) SELECT id FROM users WHERE admin=0 AND id NOT IN (SELECT owner FROM workspaces);`

const agentSchema = `
CREATE TABLE IF NOT EXISTS agent_threads(id INTEGER PRIMARY KEY AUTOINCREMENT,owner INTEGER NOT NULL,title TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS agent_scopes(thread INTEGER PRIMARY KEY REFERENCES agent_threads(id), body BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS agent_turns(id INTEGER PRIMARY KEY,thread INTEGER NOT NULL REFERENCES agent_threads(id),question TEXT NOT NULL,answer TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS agent_turn_cards(turn INTEGER PRIMARY KEY REFERENCES agent_turns(id) ON DELETE CASCADE,body BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS agent_history ON agent_turns(thread,id);
CREATE TABLE IF NOT EXISTS agent_memories(id INTEGER PRIMARY KEY AUTOINCREMENT,owner INTEGER NOT NULL,kind TEXT NOT NULL,body TEXT NOT NULL,source TEXT NOT NULL,updated TEXT DEFAULT CURRENT_TIMESTAMP);
`

const ibkrCashFlowSchema = `
CREATE TABLE IF NOT EXISTS ibkr_cash_flow_periods (
	account TEXT NOT NULL, currency TEXT NOT NULL, first_day TEXT NOT NULL, last_day TEXT NOT NULL,
	PRIMARY KEY (account, currency, first_day, last_day)
);
CREATE TABLE IF NOT EXISTS ibkr_cash_flow_days (
	account TEXT NOT NULL, currency TEXT NOT NULL, report_date TEXT NOT NULL,
	deposits REAL NOT NULL, withdrawals REAL NOT NULL,
	PRIMARY KEY (account, currency, report_date)
);`

const ibkrSyncStatusSchema = `CREATE TABLE IF NOT EXISTS ibkr_sync_status (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	payload TEXT NOT NULL
)`

const ibkrImportHistorySchema = `
	CREATE TABLE IF NOT EXISTS ibkr_import_history (
		id INTEGER PRIMARY KEY,
		source TEXT NOT NULL,
		payload TEXT NOT NULL
	);
	INSERT INTO ibkr_import_history (id, source, payload)
		SELECT 0, 'sync', payload FROM ibkr_sync_status
		WHERE NOT EXISTS (SELECT 1 FROM ibkr_import_history WHERE source = 'sync');
`

const ibkrImportActivitySchema = `CREATE TABLE IF NOT EXISTS ibkr_import_activity (
	id INTEGER PRIMARY KEY,
	kind TEXT NOT NULL,
	outcome TEXT NOT NULL,
	occurred_at TEXT NOT NULL,
	detail TEXT NOT NULL
)`

const leapsSchema = `
	CREATE TABLE IF NOT EXISTS leaps_daily (
		date TEXT PRIMARY KEY NOT NULL,
		close REAL CHECK (close > 0),
		vix REAL CHECK (vix > 0)
	)`

const pmccSchema = `
CREATE TABLE IF NOT EXISTS pmcc_strategies (
	id INTEGER PRIMARY KEY,
	payload TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS pmcc_strategy_legs (
	open_id TEXT PRIMARY KEY,
	strategy_id INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS pmcc_strategy_legs_by_strategy ON pmcc_strategy_legs (strategy_id);`

const authSchema = `
CREATE TABLE users (
 id INTEGER PRIMARY KEY, username TEXT NOT NULL UNIQUE COLLATE NOCASE,
 password TEXT NOT NULL, admin INTEGER NOT NULL DEFAULT 0,
 enabled INTEGER NOT NULL DEFAULT 1, must_change INTEGER NOT NULL DEFAULT 0,
 created INTEGER NOT NULL DEFAULT (unixepoch()),
 CHECK((admin=1 AND username='dongyu' AND enabled=1) OR (admin=0 AND username!='dongyu'))
);
CREATE TABLE invites (
 id INTEGER PRIMARY KEY, digest BLOB UNIQUE NOT NULL, created INTEGER NOT NULL DEFAULT (unixepoch()),
 used_by INTEGER UNIQUE REFERENCES users(id), revoked INTEGER
);
CREATE TABLE sessions (
 digest BLOB PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id), expires INTEGER NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_expiry ON sessions(expires);
PRAGMA user_version=1;`

const ibkrNAVBackfillSchema = `CREATE TABLE IF NOT EXISTS ibkr_nav_backfill (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	payload TEXT NOT NULL,
	config_key TEXT NOT NULL
)`

const ibkrNAVSchema = `CREATE TABLE IF NOT EXISTS ibkr_daily_nav (
	account TEXT NOT NULL,
	report_date TEXT NOT NULL,
	currency TEXT NOT NULL,
	nav REAL NOT NULL,
	synced_at TEXT NOT NULL,
	PRIMARY KEY (account, currency, report_date)
)`

func (c fixtureConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}
