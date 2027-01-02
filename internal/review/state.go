package review

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
)

var ErrNotReady = errors.New("工作空间的复盘资料尚未就绪")
var ErrStale = errors.New("交易或复盘已变化，请刷新后核对")

func NewID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Initialize runs only when binding a live service, after any offline copy.
// Each batch commits its derived references and its cursor together.
func Initialize(ctx context.Context, db *sql.DB, advance func(context.Context, *sql.Tx, string) (string, bool, error)) error {
	salt, err := NewID()
	if err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO review_group_state(scope_key,detail) VALUES ('lock',?) ON DUPLICATE KEY UPDATE scope_key=scope_key`, salt); err != nil {
		return err
	}
	for {
		done, err := initializeBatch(ctx, db, advance)
		if err != nil || done {
			return err
		}
	}
}
func initializeBatch(ctx context.Context, db *sql.DB, advance func(context.Context, *sql.Tx, string) (string, bool, error)) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := lockRow(ctx, tx); err != nil {
		return false, err
	}
	var done bool
	var cursor string
	err = tx.QueryRowContext(ctx, "SELECT revision,detail FROM review_group_state WHERE scope_key='archive'").Scan(&done, &cursor)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if done {
		return true, tx.Commit()
	}
	next, done, err := advance(ctx, tx, cursor)
	if err != nil {
		return false, err
	}
	if !done && next == cursor {
		return false, errors.New("归档索引补建未前进")
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO review_group_state(scope_key,revision,detail) VALUES ('archive',?,?)
 AS incoming ON DUPLICATE KEY UPDATE revision=incoming.revision,detail=incoming.detail`, done, next); err != nil {
		return false, err
	}
	return done, tx.Commit()
}

func lockRow(ctx context.Context, tx *sql.Tx) (string, error) {
	var key string
	err := tx.QueryRowContext(ctx, "SELECT detail FROM review_group_state WHERE scope_key='lock' FOR UPDATE").Scan(&key)
	if errors.Is(err, sql.ErrNoRows) || err == nil && key == "" {
		return "", ErrNotReady
	}
	return key, err
}

// Lock must precede the first consistent read. A failed/missing lock is never
// interpreted as an empty workspace, even for the first membership assignment.
func Lock(ctx context.Context, tx *sql.Tx) (string, error) {
	key, err := lockRow(ctx, tx)
	if err != nil {
		return "", err
	}
	return key, Ready(ctx, tx)
}

func Ready(ctx context.Context, tx *sql.Tx) error {
	var ready bool
	err := tx.QueryRowContext(ctx, "SELECT revision FROM review_group_state WHERE scope_key='archive'").Scan(&ready)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !ready {
		return ErrNotReady
	}
	return err
}
func Revision(ctx context.Context, tx *sql.Tx, key string) (int64, error) {
	var rev int64
	err := tx.QueryRowContext(ctx, "SELECT revision FROM review_group_state WHERE scope_key=?", key).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return rev, err
}
func Bump(ctx context.Context, tx *sql.Tx, key string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO review_group_state(scope_key,revision) VALUES (?,1)
 AS incoming ON DUPLICATE KEY UPDATE revision=review_group_state.revision+1`, key)
	return err
}

// Target detects a different workspace, closing key or incarnation of the row.
// It is an optimistic concurrency token, never a substitute for authorization.
func Target(space, row, ref string, version int64) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", space, row, ref, version))))
}

// WorkspaceKey reads the same immutable namespace as Lock without acquiring a write lock.
func WorkspaceKey(ctx context.Context, tx *sql.Tx) (string, error) {
	var value string
	err := tx.QueryRowContext(ctx, "SELECT detail FROM review_group_state WHERE scope_key='lock'").Scan(&value)
	if errors.Is(err, sql.ErrNoRows) || err == nil && value == "" {
		return "", ErrNotReady
	}
	return value, err
}
