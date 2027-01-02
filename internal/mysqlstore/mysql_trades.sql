CREATE TABLE IF NOT EXISTS trades (
    id VARCHAR(191) PRIMARY KEY NOT NULL,
    asset VARCHAR(191) NOT NULL,
    market VARCHAR(191) NOT NULL,
    side VARCHAR(191) NOT NULL CHECK (side IN ('long', 'short')),
    trade_date VARCHAR(191) NOT NULL,
    entry DOUBLE NOT NULL CHECK (entry > 0),
    `exit` DOUBLE NOT NULL CHECK (`exit` >= 0),
    quantity DOUBLE NOT NULL CHECK (quantity > 0),
    fees DOUBLE NOT NULL CHECK (fees >= 0),
    note LONGTEXT NOT NULL DEFAULT (''),
    created_at VARCHAR(40) NOT NULL DEFAULT (UTC_TIMESTAMP()),
    option_type VARCHAR(191) NOT NULL DEFAULT '',
    strike DOUBLE NOT NULL DEFAULT 0,
    expiration VARCHAR(191) NOT NULL DEFAULT '',
    multiplier DOUBLE NOT NULL DEFAULT 1,
    ibkr_realized DOUBLE,
    open_date VARCHAR(191) NOT NULL DEFAULT '',
    ibkr_close_id VARCHAR(191) NOT NULL DEFAULT '',
    opened_at VARCHAR(191) NOT NULL DEFAULT '',
    ibkr_open_id VARCHAR(191) NOT NULL DEFAULT '',
    fee_rebate DOUBLE NOT NULL DEFAULT 0,
    KEY trades_review_date (trade_date,ibkr_close_id),
    KEY trades_review_closing (ibkr_close_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS review_group_state (
    scope_key VARCHAR(255) PRIMARY KEY,
    revision BIGINT NOT NULL DEFAULT 0,
    detail LONGTEXT NOT NULL DEFAULT ('')
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS review_groups (
    id VARCHAR(64) PRIMARY KEY,
    trade_date VARCHAR(10) NOT NULL,
    account VARCHAR(191) NOT NULL,
    status VARCHAR(16) NOT NULL,
    name VARCHAR(60) NOT NULL,
    note LONGTEXT NOT NULL,
    rating VARCHAR(1) NOT NULL,
    tags_json LONGTEXT NOT NULL,
    review_version BIGINT NOT NULL,
    updated_at VARCHAR(40) NOT NULL,
    closed_at VARCHAR(40) NOT NULL,
    INDEX review_by_day(trade_date,status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS review_group_members (
    is_closing INTEGER NOT NULL,
    ref_id VARCHAR(191) NOT NULL,
    trade_date VARCHAR(10) NOT NULL,
    account VARCHAR(191) NOT NULL,
    group_id VARCHAR(64),
    PRIMARY KEY (is_closing,ref_id),
    INDEX review_member_day(trade_date),
    FOREIGN KEY (group_id) REFERENCES review_groups(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS review_group_pending (
    id VARCHAR(64) PRIMARY KEY,
    kind VARCHAR(32) NOT NULL,
    original_date VARCHAR(10) NOT NULL,
    target_date VARCHAR(10) NOT NULL,
    original_ref VARCHAR(200) NOT NULL,
    candidate_ref VARCHAR(200) NOT NULL,
    group_id VARCHAR(64) NOT NULL,
    phase VARCHAR(24) NOT NULL,
    masked_row VARCHAR(191),
    masked_version BIGINT,
    details LONGTEXT NOT NULL,
    INDEX review_pending_day(original_date),
    INDEX review_pending_target(target_date),
    INDEX review_pending_ref(candidate_ref,phase),
    INDEX review_pending_mask(masked_row,masked_version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS trade_tags (
    is_closing INTEGER NOT NULL,
    ref_id VARCHAR(191) NOT NULL,
    tags_json LONGTEXT NOT NULL,
    PRIMARY KEY (is_closing, ref_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS closing_notes (
    ref_id VARCHAR(191) PRIMARY KEY NOT NULL,
    review_note LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS trade_ratings (
    is_closing INTEGER NOT NULL,
    ref_id VARCHAR(191) NOT NULL,
    rating VARCHAR(1) NOT NULL CHECK (rating IN ('A','B','C')),
    PRIMARY KEY (is_closing, ref_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_closings (
    id VARCHAR(191) PRIMARY KEY NOT NULL,
    fingerprint LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS review_preferences (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    value LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS review_sessions (
    id VARCHAR(191) PRIMARY KEY,
    date_from VARCHAR(191) NOT NULL,
    date_to VARCHAR(191) NOT NULL,
    updated_at VARCHAR(191) NOT NULL,
    revision BIGINT NOT NULL,
    transcript LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS review_rules (
    seq BIGINT AUTO_INCREMENT UNIQUE,
    id VARCHAR(191) PRIMARY KEY NOT NULL,
    kind VARCHAR(191) NOT NULL CHECK (kind IN ('style', 'data')),
    text LONGTEXT NOT NULL,
    scope VARCHAR(191) NOT NULL,
    enabled BIGINT NOT NULL CHECK (enabled IN (0, 1))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_sync_status (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    payload LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_import_history (
    id BIGINT PRIMARY KEY AUTO_INCREMENT,
    source VARCHAR(191) NOT NULL,
    payload LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_daily_nav (
    account VARCHAR(191) NOT NULL,
    report_date VARCHAR(191) NOT NULL,
    currency VARCHAR(191) NOT NULL,
    nav DOUBLE NOT NULL,
    synced_at VARCHAR(191) NOT NULL,
    PRIMARY KEY (account, currency, report_date)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_flex_config (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    revision BIGINT NOT NULL CHECK (revision > 0),
    state VARCHAR(20) NOT NULL,
    format_version INT NOT NULL,
    key_id VARCHAR(64),
    nonce VARBINARY(32),
    ciphertext BLOB,
    verified INT NOT NULL DEFAULT 0,
    updated_at VARCHAR(40) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_nav_backfill (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    payload LONGTEXT NOT NULL,
    config_key VARCHAR(128) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_cash_flow_periods (
    account VARCHAR(191) NOT NULL,
    currency VARCHAR(191) NOT NULL,
    first_day VARCHAR(191) NOT NULL,
    last_day VARCHAR(191) NOT NULL,
    PRIMARY KEY (account, currency, first_day, last_day)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_cash_flow_days (
    account VARCHAR(191) NOT NULL,
    currency VARCHAR(191) NOT NULL,
    report_date VARCHAR(191) NOT NULL,
    deposits DOUBLE NOT NULL,
    withdrawals DOUBLE NOT NULL,
    PRIMARY KEY (account, currency, report_date)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_trade_backfill (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    config_key VARCHAR(128) NOT NULL,
    payload LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_trade_executions (
    config_key VARCHAR(128) NOT NULL,
    account VARCHAR(191) NOT NULL,
    trade_id VARCHAR(384) NOT NULL,
    trade_date VARCHAR(191) NOT NULL,
    payload LONGTEXT NOT NULL,
    PRIMARY KEY (config_key, account, trade_id),
    INDEX ibkr_trade_execution_dates(config_key, trade_date)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_trade_execution_refs (
    config_key VARCHAR(128) NOT NULL,
    account VARCHAR(191) NOT NULL,
    close_key VARCHAR(64) NOT NULL,
    trade_id VARCHAR(384) NOT NULL,
    PRIMARY KEY (config_key,account,close_key),
    UNIQUE (config_key,account,trade_id),
    FOREIGN KEY (config_key,account,trade_id)
        REFERENCES ibkr_trade_executions(config_key,account,trade_id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_refresh (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    payload LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_import_activity (
    id BIGINT PRIMARY KEY AUTO_INCREMENT,
    kind VARCHAR(191) NOT NULL,
    outcome VARCHAR(191) NOT NULL,
    occurred_at VARCHAR(191) NOT NULL,
    detail LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_close_accounts (
    close_id VARCHAR(191) PRIMARY KEY,
    account VARCHAR(191) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS pmcc_strategies (
    id BIGINT PRIMARY KEY AUTO_INCREMENT,
    payload LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS pmcc_strategy_legs (
    open_id VARCHAR(191) PRIMARY KEY,
    strategy_id BIGINT NOT NULL,
    INDEX pmcc_strategy_legs_by_strategy(strategy_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS leaps_daily (
    date VARCHAR(191) PRIMARY KEY NOT NULL,
    close DOUBLE CHECK (close > 0),
    vix DOUBLE CHECK (vix > 0),
    high DOUBLE CHECK (high > 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS pmcc_position_days (
    account VARCHAR(191) NOT NULL,
    report_date VARCHAR(191) NOT NULL,
    payload LONGTEXT NOT NULL,
    PRIMARY KEY (account, report_date)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS pmcc_settlements (
    id VARCHAR(191) PRIMARY KEY NOT NULL,
    payload LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS leaps_rebound_records (
    lot_id VARCHAR(191) PRIMARY KEY,
    revision BIGINT NOT NULL,
    payload LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS leaps_rebound_vetoes (
    batch_key VARCHAR(191) PRIMARY KEY,
    reason LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_sync_attempts (
    run_id VARCHAR(191) NOT NULL,
    attempt BIGINT NOT NULL,
    kind VARCHAR(191) NOT NULL,
    started_at VARCHAR(191) NOT NULL,
    payload LONGTEXT NOT NULL,
    PRIMARY KEY (run_id, attempt),
    INDEX ibkr_sync_attempt_dates(started_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS risk_budgets (
    account VARCHAR(191) NOT NULL,
    currency VARCHAR(191) NOT NULL CHECK(currency='USD'),
    floor_cents BIGINT NOT NULL CHECK(floor_cents >= 0),
    PRIMARY KEY(account, currency)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS agent_threads (
    id BIGINT PRIMARY KEY AUTO_INCREMENT,
    owner BIGINT NOT NULL,
    title LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS agent_turns (
    id BIGINT PRIMARY KEY AUTO_INCREMENT,
    thread BIGINT NOT NULL,
    FOREIGN KEY (thread) REFERENCES agent_threads(id),
    question LONGTEXT NOT NULL,
    answer LONGTEXT NOT NULL,
    INDEX agent_history(thread, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS agent_memories (
    id BIGINT PRIMARY KEY AUTO_INCREMENT,
    owner BIGINT NOT NULL,
    kind VARCHAR(191) NOT NULL,
    body LONGTEXT NOT NULL,
    source VARCHAR(191) NOT NULL,
    updated VARCHAR(40) DEFAULT (UTC_TIMESTAMP())
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS agent_scopes (
    thread BIGINT PRIMARY KEY,
    FOREIGN KEY (thread) REFERENCES agent_threads(id),
    body LONGBLOB NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS agent_turn_cards (
    turn BIGINT PRIMARY KEY,
    FOREIGN KEY (turn) REFERENCES agent_turns(id) ON DELETE CASCADE,
    body LONGBLOB NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS market_closes (
    symbol VARCHAR(191) NOT NULL,
    session VARCHAR(191) NOT NULL,
    close DOUBLE NOT NULL CHECK(close>0),
    source VARCHAR(191) NOT NULL,
    PRIMARY KEY(symbol, session)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS demo_seed (
    version BIGINT PRIMARY KEY
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_sync_receipts (
    kind VARCHAR(24) PRIMARY KEY,
    payload LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_sync_plans (
    grant_id VARCHAR(64) PRIMARY KEY,
    revoked BIGINT NOT NULL DEFAULT 0,
    payload LONGTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_sync_work (
    grant_id VARCHAR(64) NOT NULL,
    kind VARCHAR(24) NOT NULL,
    payload LONGTEXT NOT NULL,
    PRIMARY KEY (grant_id, kind),
    FOREIGN KEY (grant_id) REFERENCES ibkr_sync_plans(grant_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
