CREATE TABLE IF NOT EXISTS users (
    id BIGINT PRIMARY KEY AUTO_INCREMENT,
    username VARCHAR(128) COLLATE utf8mb4_0900_as_ci NOT NULL UNIQUE,
    password VARCHAR(191) NOT NULL,
    admin BIGINT NOT NULL DEFAULT 0,
    enabled BIGINT NOT NULL DEFAULT 1,
    must_change BIGINT NOT NULL DEFAULT 0,
    created BIGINT NOT NULL DEFAULT (unix_timestamp()),
    CHECK((admin=1 AND username='dongyu' AND enabled=1) OR (admin=0 AND username!='dongyu'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS invites (
    id BIGINT PRIMARY KEY AUTO_INCREMENT,
    digest BINARY(32) UNIQUE NOT NULL,
    created BIGINT NOT NULL DEFAULT (unix_timestamp()),
    used_by BIGINT UNIQUE,
    FOREIGN KEY (used_by) REFERENCES users(id),
    revoked BIGINT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS sessions (
    digest BINARY(32) PRIMARY KEY,
    user_id BIGINT NOT NULL,
    FOREIGN KEY (user_id) REFERENCES users(id),
    expires BIGINT NOT NULL,
    INDEX sessions_user(user_id),
    INDEX sessions_expiry(expires)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS workspaces (
    owner BIGINT PRIMARY KEY,
    FOREIGN KEY (owner) REFERENCES users(id) ON DELETE CASCADE,
    folder CHAR(32) NOT NULL UNIQUE DEFAULT (lower(hex(random_bytes(16)))),
    demo BIGINT NOT NULL DEFAULT 1 CHECK(demo IN (0, 1))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS guest_events (
    visit_key CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    seq INT NOT NULL,
    occurred_ms BIGINT NOT NULL,
    received_ms BIGINT NOT NULL,
    active_ms INT NOT NULL,
    action_code VARCHAR(24) NOT NULL,
    source_code VARCHAR(12) NOT NULL,
    device VARCHAR(12) NOT NULL,
    PRIMARY KEY (visit_key, seq),
    INDEX guest_events_time (occurred_ms)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS guest_visit_visitors (
    visit_key CHAR(32) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
    visitor_key CHAR(32) CHARACTER SET ascii COLLATE ascii_bin,
    expires_ms BIGINT NOT NULL,
    INDEX guest_visit_visitors_expiry (expires_ms)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS ibkr_schedule_index (
    space_key VARCHAR(64) PRIMARY KEY,
    owner BIGINT NOT NULL,
    grant_id VARCHAR(64) NOT NULL,
    revision CHAR(32) NOT NULL,
    due_at BIGINT NOT NULL,
    INDEX ibkr_due(due_at, space_key),
    FOREIGN KEY (owner) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;

CREATE TABLE IF NOT EXISTS signal_daily (
    symbol VARCHAR(3) NOT NULL CHECK (symbol IN ('SPY','VIX')),
    session CHAR(10) NOT NULL,
    close DOUBLE NOT NULL CHECK (close > 0),
    source VARCHAR(32) NOT NULL,
    acquired_ms BIGINT NOT NULL,
    PRIMARY KEY (symbol, session)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_bin;
