package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

type trade struct {
	ID           string   `json:"id"`
	Asset        string   `json:"asset"`
	Market       string   `json:"market"`
	OptionType   string   `json:"optionType"`
	Side         string   `json:"side"`
	Date         string   `json:"date"`
	Strike       float64  `json:"strike"`
	Expiration   string   `json:"expiration"`
	Entry        float64  `json:"entry,omitempty"`
	Exit         float64  `json:"exit"`
	Quantity     float64  `json:"quantity"`
	Multiplier   float64  `json:"multiplier"`
	Fees         float64  `json:"fees"`
	Note         string   `json:"note"`
	IBKRRealized *float64 `json:"ibkrRealized,omitempty"`
	OpenDate     string   `json:"openDate,omitempty"`
	OpenedAt     string   `json:"openedAt,omitempty"`
	IBKRCloseID  string   `json:"ibkrCloseId,omitempty"`
	IBKROpenID   string   `json:"ibkrOpenId,omitempty"`
}

type apiError struct {
	Error string `json:"error"`
}

type service struct {
	db                   *sql.DB
	navBackfillMu        sync.Mutex
	navBackfillRunning   bool
	tradeBackfillMu      sync.Mutex
	tradeBackfillRunning bool
	tradeRefreshRunning  bool
	navRefreshRunning    bool
	refreshMu            sync.Mutex
	refreshRunning       bool
}

// Run opens the local database and starts the HTTP service.
func Run() error {
	dbPath := envOr("DB_PATH", "./data/trades.db")
	addr := envOr("LISTEN_ADDR", "127.0.0.1:8080")
	origin, err := parseOrigin(envOr("APP_ORIGIN", "http://"+addr))
	if err != nil {
		return err
	}
	authDB, err := openIdentity(envOr("AUTH_DB_PATH", filepath.Join(filepath.Dir(dbPath), "system.db")), dbPath)
	if err != nil {
		return err
	}
	defer authDB.Close()
	db, err := openDatabase(dbPath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	app := &service{db: db}
	app.resumeNAVBackfill()
	app.resumeTradeBackfill()
	app.resumeIBKRRefresh()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", app.handleAPI)
	mux.HandleFunc("/", serveApp)

	server := &http.Server{
		Addr:              addr,
		Handler:           &authServer{db: authDB, origin: origin, next: mux},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("回看交易日志已启动：http://%s（SQLite: %s）", addr, dbPath)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve HTTP: %w", err)
	}
	return nil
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

	db, err := sql.Open("sqlite", dsn.String())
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
	const schema = `
		CREATE TABLE IF NOT EXISTS risk_budgets (
            account TEXT NOT NULL, currency TEXT NOT NULL CHECK(currency='USD'),
            floor_cents INTEGER NOT NULL CHECK(floor_cents >= 0),
            PRIMARY KEY(account,currency)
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
	if _, err := db.ExecContext(ctx, ibkrRefreshSchema); err != nil {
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
	if _, err := db.ExecContext(ctx, reviewMemorySchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create review memory schema: %w", err)
	}
	if _, err := db.ExecContext(ctx, leapsSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create LEAPS data table: %w", err)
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

func (s *service) handleAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/api/agent" {
		s.agentAPI(w, r)
		return
	}
	switch r.URL.Path {
	case "/api/leaps/research":
		s.handleLEAPSResearch(w, r)
		return
	case "/api/leaps/import":
		s.importLEAPSDays(w, r)
		return
	}
	if r.URL.Path == "/api/market/events" {
		serveMarketEvents(w, r)
		return
	}
	if r.URL.Path == "/api/market/signals/history" {
		serveMarketSignalHistory(w, r)
		return
	}
	if r.URL.Path == "/api/market/snapshot" {
		serveMarketSnapshot(w, r)
		return
	}
	if r.URL.Path == "/api/market/candles" {
		serveMarketCandles(w, r, "")
		return
	}
	if r.URL.Path == "/api/market/spy" {
		serveSPYHistory(w, r)
		return
	}
	if r.URL.Path == "/api/health" {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if r.URL.Path == "/api/review/rules" {
		s.reviewRulesAPI(w, r)
		return
	}
	if r.URL.Path == "/api/review/preferences" {
		s.reviewPreferencesAPI(w, r)
		return
	}
	if r.URL.Path == "/api/review" {
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		s.reviewTrades(w, r)
		return
	}
	if r.URL.Path == "/api/ibkr/import-activity" {
		s.getIBKRImportActivity(w, r)
		return
	}
	if r.URL.Path == "/api/ibkr/sources" {
		s.getIBKRSourceStatus(w, r)
		return
	}
	if r.URL.Path == "/api/ibkr/refresh" {
		s.handleIBKRRefresh(w, r)
		return
	}
	if r.URL.Path == "/api/ibkr/cash-flow/sync" {
		s.trackIBKRImport(w, r, "cash", true, s.syncIBKRCashFlow)
		return
	}
	switch r.URL.Path {
	case "/api/positions":
		s.handlePositions(w, r)
		return
	case "/api/risk/budget":
		s.handleBudget(w, r)
		return
	case "/api/risk/stress":
		s.handleAccountStress(w, r)
		return
	case "/api/risk":
		s.handleRisk(w, r)
		return
	case "/api/pmcc":
		s.handlePMCC(w, r)
		return
	case "/api/pmcc/scenario":
		s.handlePMCCScenario(w, r)
		return
	case "/api/pmcc/positions/import":
		s.importPMCCPositions(w, r)
		return
	case "/api/pmcc/positions/sync":
		s.trackIBKRImport(w, r, "positions", true, s.syncPMCCPositions)
		return
	}
	if r.URL.Path == "/api/ibkr/drawdown/trades" {
		s.getDrawdownTradeScope(w, r)
		return
	}
	if r.URL.Path == "/api/ibkr/nav/adjusted" {
		s.getIBKRAdjustedNAV(w, r)
		return
	}
	if r.URL.Path == "/api/ibkr/nav" {
		s.getIBKRNAV(w, r)
		return
	}
	if r.URL.Path == "/api/ibkr/nav/backfill" {
		s.handleNAVBackfill(w, r)
		return
	}
	if r.URL.Path == "/api/ibkr/nav/sync" {
		s.trackIBKRImport(w, r, "nav", true, s.syncIBKRNAV)
		return
	}
	if r.URL.Path == "/api/import/ibkr/backfill" {
		s.handleTradeBackfill(w, r)
		return
	}
	if r.URL.Path == "/api/import/ibkr/history" {
		s.getIBKRImportHistory(w, r)
		return
	}
	if r.URL.Path == "/api/import/ibkr/sync/status" {
		s.getIBKRSyncStatus(w, r)
		return
	}
	if r.URL.Path == "/api/import/ibkr/sync" {
		s.trackIBKRImport(w, r, "trades", false, s.syncIBKR)
		return
	}
	if r.URL.Path == "/api/import/ibkr" {
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		s.trackIBKRImport(w, r, "xml", false, s.importIBKR)
		return
	}
	if r.URL.Path == "/api/trades" {
		switch r.Method {
		case http.MethodGet:
			s.listTrades(w, r)
		case http.MethodPost:
			s.createTrade(w, r)
		default:
			methodNotAllowed(w, http.MethodGet, http.MethodPost)
		}
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/trades/") {
		writeError(w, http.StatusNotFound, "API 路径不存在")
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/trades/")
	if !validID(id) {
		writeError(w, http.StatusBadRequest, "交易记录 ID 无效")
		return
	}
	switch r.Method {
	case http.MethodPut:
		s.upsertTrade(w, r, id)
	case http.MethodDelete:
		s.deleteTrade(w, r, id)
	default:
		methodNotAllowed(w, http.MethodPut, http.MethodDelete)
	}
}

func (s *service) listTrades(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, asset, market, option_type, side, trade_date, strike, expiration,
			CASE WHEN ibkr_realized IS NULL THEN entry ELSE 0 END, exit, quantity, multiplier, fees - fee_rebate, note, ibkr_realized, open_date, ibkr_close_id, opened_at, ibkr_open_id
		FROM trades
		ORDER BY trade_date DESC, created_at DESC, id DESC`)
	if err != nil {
		log.Printf("list trades: %v", err)
		writeError(w, http.StatusInternalServerError, "读取交易记录失败")
		return
	}
	defer rows.Close()

	trades := make([]trade, 0)
	for rows.Next() {
		var item trade
		if err := rows.Scan(
			&item.ID, &item.Asset, &item.Market, &item.OptionType, &item.Side, &item.Date,
			&item.Strike, &item.Expiration, &item.Entry, &item.Exit, &item.Quantity,
			&item.Multiplier, &item.Fees, &item.Note, &item.IBKRRealized, &item.OpenDate, &item.IBKRCloseID, &item.OpenedAt, &item.IBKROpenID,
		); err != nil {
			log.Printf("scan trade: %v", err)
			writeError(w, http.StatusInternalServerError, "读取交易记录失败")
			return
		}
		trades = append(trades, item)
	}
	if err := rows.Err(); err != nil {
		log.Printf("iterate trades: %v", err)
		writeError(w, http.StatusInternalServerError, "读取交易记录失败")
		return
	}
	writeJSON(w, http.StatusOK, trades)
}

func insertTrade(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, item trade) (sql.Result, error) {
	entry := item.Entry
	if item.IBKRRealized != nil {
		// The legacy schema requires a positive entry. Reads omit it for broker-P/L records.
		entry = 1
	}
	return db.ExecContext(ctx, `
		INSERT INTO trades (id, asset, market, option_type, side, trade_date, strike, expiration,
			entry, exit, quantity, multiplier, fees, fee_rebate, note, ibkr_realized, open_date, ibkr_close_id, opened_at, ibkr_open_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING`,
		item.ID, item.Asset, item.Market, item.OptionType, item.Side, item.Date,
		item.Strike, item.Expiration, entry, item.Exit, item.Quantity,
		item.Multiplier, max(0, item.Fees), max(0, -item.Fees), item.Note, item.IBKRRealized, item.OpenDate, item.IBKRCloseID, item.OpenedAt, item.IBKROpenID,
	)
}

func (s *service) createTrade(w http.ResponseWriter, r *http.Request) {
	var item trade
	if !decodeTrade(w, r, &item) || !validateTrade(w, &item) {
		return
	}
	result, err := insertTrade(r.Context(), s.db, item)
	if err != nil {
		log.Printf("create trade: %v", err)
		writeError(w, http.StatusInternalServerError, "保存交易记录失败")
		return
	}
	changed, err := result.RowsAffected()
	if err != nil {
		log.Printf("check created trade: %v", err)
		writeError(w, http.StatusInternalServerError, "保存交易记录失败")
		return
	}
	if changed == 0 {
		writeError(w, http.StatusConflict, "交易记录 ID 已存在")
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *service) upsertTrade(w http.ResponseWriter, r *http.Request, id string) {
	var item trade
	if !decodeTrade(w, r, &item) {
		return
	}
	item.ID = id
	if !validateTrade(w, &item) {
		return
	}
	err := s.db.QueryRowContext(r.Context(), `
		INSERT INTO trades (id, asset, market, option_type, side, trade_date, strike, expiration,
			entry, exit, quantity, multiplier, fees, fee_rebate, note, open_date)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			asset = excluded.asset, market = excluded.market, option_type = excluded.option_type,
			side = excluded.side, trade_date = excluded.trade_date, strike = excluded.strike,
			expiration = excluded.expiration, entry = excluded.entry, exit = excluded.exit,
			quantity = excluded.quantity, multiplier = excluded.multiplier,
			fees = excluded.fees, fee_rebate = excluded.fee_rebate, note = excluded.note, open_date = excluded.open_date,
			opened_at = CASE WHEN trades.open_date = excluded.open_date THEN trades.opened_at ELSE '' END,
			ibkr_open_id = CASE WHEN trades.open_date = excluded.open_date THEN trades.ibkr_open_id ELSE '' END
		WHERE trades.ibkr_realized IS NULL
		RETURNING ibkr_close_id, opened_at, ibkr_open_id`,
		item.ID, item.Asset, item.Market, item.OptionType, item.Side, item.Date,
		item.Strike, item.Expiration, item.Entry, item.Exit, item.Quantity,
		item.Multiplier, max(0, item.Fees), max(0, -item.Fees), item.Note, item.OpenDate,
	).Scan(&item.IBKRCloseID, &item.OpenedAt, &item.IBKROpenID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusConflict, "请重新导入含开仓的 IBKR 报表以补全该记录")
		return
	}
	if err != nil {
		log.Printf("upsert trade: %v", err)
		writeError(w, http.StatusInternalServerError, "保存交易记录失败")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *service) deleteTrade(w http.ResponseWriter, r *http.Request, id string) {
	result, err := s.db.ExecContext(r.Context(), "DELETE FROM trades WHERE id = ?", id)
	if err != nil {
		log.Printf("delete trade: %v", err)
		writeError(w, http.StatusInternalServerError, "删除交易记录失败")
		return
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		log.Printf("check deleted trade: %v", err)
		writeError(w, http.StatusInternalServerError, "删除交易记录失败")
		return
	}
	if deleted == 0 {
		writeError(w, http.StatusNotFound, "交易记录不存在")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodeTrade(w http.ResponseWriter, r *http.Request, item *trade) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(item); err != nil {
		writeError(w, http.StatusBadRequest, "请求内容不是有效的交易记录")
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "请求只能包含一条交易记录")
		return false
	}
	return true
}

func validateTrade(w http.ResponseWriter, item *trade) bool {
	if item.IBKRRealized != nil || item.IBKRCloseID != "" || item.OpenedAt != "" || item.IBKROpenID != "" {
		writeError(w, http.StatusBadRequest, "券商已实现盈亏仅支持通过 IBKR 导入")
		return false
	}
	if err := checkTrade(item); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func checkTrade(item *trade) error {
	item.Asset = strings.TrimSpace(item.Asset)
	item.Market = strings.TrimSpace(item.Market)
	item.Note = strings.TrimSpace(item.Note)
	if item.Market == "" {
		item.Market = "美股期权"
	}
	if !validID(item.ID) ||
		utf8.RuneCountInString(item.Asset) < 1 || utf8.RuneCountInString(item.Asset) > 24 ||
		utf8.RuneCountInString(item.Market) > 30 ||
		utf8.RuneCountInString(item.Note) > 300 ||
		(item.OptionType != "call" && item.OptionType != "put") ||
		(item.Side != "long" && item.Side != "short") ||
		!finite(item.Strike) || item.Strike <= 0 ||
		(item.IBKRRealized == nil && (!finite(item.Entry) || item.Entry <= 0)) ||
		!finite(item.Exit) || item.Exit < 0 ||
		!finite(item.Quantity) || item.Quantity <= 0 || item.Quantity != math.Trunc(item.Quantity) ||
		!finite(item.Multiplier) || item.Multiplier <= 0 || item.Multiplier != math.Trunc(item.Multiplier) ||
		!finite(item.Fees) {
		return errors.New("期权记录包含无效字段")
	}
	date, err := time.Parse("2006-01-02", item.Date)
	if err != nil || date.Format("2006-01-02") != item.Date || item.Date > time.Now().Format("2006-01-02") {
		return errors.New("平仓日期无效或晚于今天")
	}
	if item.OpenDate != "" {
		open, err := time.Parse(time.DateOnly, item.OpenDate)
		if err != nil || open.After(date) {
			return errors.New("开仓日期无效或晚于平仓日期")
		}
	}
	expiration, err := time.Parse("2006-01-02", item.Expiration)
	if err != nil || expiration.Format("2006-01-02") != item.Expiration || item.Expiration < item.Date {
		return errors.New("到期日无效或早于平仓日期")
	}
	return nil
}

func validID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, char := range id {
		if !(char >= 'a' && char <= 'z') &&
			!(char >= 'A' && char <= 'Z') &&
			!(char >= '0' && char <= '9') &&
			char != '-' && char != '_' && char != '.' {
			return false
		}
	}
	return true
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func methodNotAllowed(w http.ResponseWriter, allowed ...string) {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	writeError(w, http.StatusMethodNotAllowed, "请求方法不支持")
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write JSON response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, apiError{Error: message})
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
