package ingestion

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"sync"
	"time"
)

const adminBinding = "administrator/trades"

type flexConnection struct {
	binding   string
	mu        sync.Mutex
	active    int
	scheduled int
}

// New deliberately leaves online requests disabled. Only the server's
// workspace factory can opt a service into administrator or personal access.
func NewAdmin(db *sql.DB) *Service {
	s := New(db)
	s.flex.binding = adminBinding
	return s
}
func NewPersonal(db *sql.DB, folder string) *Service {
	s := New(db)
	if folder != "" {
		s.flex.binding = "personal/" + folder
	}
	return s
}

type flexRecord struct {
	revision          int64
	state             string
	format            int
	keyID             string
	nonce, ciphertext []byte
	verified          int
}

type flexSnapshot struct {
	flexValues
	revision int64
	verified int
	state    string
}

var (
	errFlexStorage      = errors.New("暂时无法读写连接，请稍后重试")
	errFlexDenied       = errors.New("当前空间没有此权限")
	errFlexRevision     = errors.New("连接已变化，请刷新后重新核对")
	errFlexBusy         = errors.New("本空间正在同步，请等待任务结束后修改连接")
	errFlexUnconfigured = errors.New("请在「数据同步 → 管理连接」中配置所需报表")
)

type flexReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readFlexRecord(ctx context.Context, db flexReader) (flexRecord, error) {
	var r flexRecord
	err := db.QueryRowContext(ctx, `SELECT revision,state,format_version,COALESCE(key_id,''),nonce,ciphertext,verified FROM ibkr_flex_config WHERE id=1`).Scan(&r.revision, &r.state, &r.format, &r.keyID, &r.nonce, &r.ciphertext, &r.verified)
	if errors.Is(err, sql.ErrNoRows) {
		return flexRecord{state: "unconfigured"}, nil
	}
	if err != nil || r.revision <= 0 {
		return flexRecord{}, errFlexStorage
	}
	return r, nil
}

func (s *Service) readFlex(ctx context.Context) (flexSnapshot, error) {
	if s.flex.binding == "" {
		return flexSnapshot{}, errFlexDenied
	}
	r, err := readFlexRecord(ctx, s.db)
	if err != nil {
		return flexSnapshot{}, err
	}
	snap := flexSnapshot{state: r.state, revision: r.revision, verified: r.verified}
	switch {
	case r.revision == 0:
		if s.flex.binding == adminBinding {
			snap.flexValues, err = readLegacyFlex()
			if err != nil {
				snap.state = "legacy-invalid"
			} else if snap.Token != "" {
				snap.state = "legacy"
			}
		}
	case r.state == "connected":
		key, _ := readFlexKey()
		snap.flexValues, err = r.open(key, s.flex.binding)
		if err != nil {
			snap.state = "unavailable"
		}
	case r.state != "disconnected":
		snap.state = "unavailable"
		err = errFlexLocked
	}
	return snap, err
}

// Read-only coverage and position views do not require an online connection.
func (s *Service) currentFlex(ctx context.Context) flexSnapshot {
	s.flex.mu.Lock()
	defer s.flex.mu.Unlock()
	snap, _ := s.readFlex(ctx)
	return snap
}

// Keep only a count while waiting for IBKR. No SQL transaction or mutex is
// held across network calls. Callers release after the last checkpoint.
func (s *Service) beginFlex(ctx context.Context) (flexSnapshot, func(), error) {
	s.flex.mu.Lock()
	defer s.flex.mu.Unlock()
	snap, err := s.readFlex(ctx)
	if err != nil {
		return flexSnapshot{}, nil, err
	}
	if snap.Token == "" {
		return flexSnapshot{}, nil, errFlexUnconfigured
	}
	s.flex.active++
	return snap, func() {
		s.flex.mu.Lock()
		s.flex.active--
		s.flex.mu.Unlock()
	}, nil
}

func flexBit(kind string) int {
	for i, k := range flexKinds {
		if kind == k {
			return 1 << i
		}
	}
	return 0
}

func (s *Service) markVerified(ctx context.Context, snap flexSnapshot, kind string) {
	bit := flexBit(kind)
	if snap.revision > 0 && bit != 0 && snap.verified&bit == 0 {
		// Verification is advisory. Never mark another revision as verified or
		// convert a committed import to a failure if this status write fails.
		_, _ = s.db.ExecContext(ctx, "UPDATE ibkr_flex_config SET verified=verified | ? WHERE id=1 AND revision=? AND state='connected'", bit, snap.revision)
	}
}

type flexReportState struct {
	Configured bool `json:"configured"`
	Verified   bool `json:"verified"`
}
type flexStatus struct {
	Revision    string                     `json:"revision"`
	State       string                     `json:"state"`
	CanSave     bool                       `json:"canSave"`
	HasCurrency bool                       `json:"hasCurrency"`
	Reports     map[string]flexReportState `json:"reports"`
	Message     string                     `json:"message,omitempty"`
}

func (s *Service) connectionStatus(ctx context.Context) (flexStatus, error) {
	s.flex.mu.Lock()
	defer s.flex.mu.Unlock()
	snap, err := s.readFlex(ctx)
	if err == errFlexStorage || err == errFlexDenied {
		return flexStatus{}, err
	}
	_, keyErr := readFlexKey()
	status := flexStatus{Revision: strconv.FormatInt(snap.revision, 10), State: snap.state, CanSave: keyErr == nil && snap.state != "unavailable", HasCurrency: snap.Currency != "", Reports: make(map[string]flexReportState)}
	if err != nil {
		status.Message = err.Error()
	} else if keyErr != nil {
		status.Message = keyErr.Error()
	}
	for _, kind := range flexKinds {
		enabled := flexConfigured(snap.credentials(kind))
		status.Reports[kind] = flexReportState{enabled, enabled && snap.verified&flexBit(kind) != 0}
	}
	return status, nil
}

type flexEdit struct {
	revision            int64
	patch               map[string]string
	migrate, disconnect bool
}

func (s *Service) editConnection(ctx context.Context, edit flexEdit) error {
	if s.flex.binding == "" || edit.migrate && s.flex.binding != adminBinding {
		return errFlexDenied
	}
	s.flex.mu.Lock()
	defer s.flex.mu.Unlock()
	if s.flex.active > 0 || s.flex.scheduled > 0 && !edit.disconnect {
		return errFlexBusy
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errFlexStorage
	}
	defer tx.Rollback()
	old, err := readFlexRecord(ctx, tx)
	if err != nil {
		return err
	}
	if old.revision != edit.revision || edit.migrate && old.revision != 0 {
		return errFlexRevision
	}
	next := flexRecord{state: "disconnected", format: flexFormat, revision: old.revision + 1}
	if edit.disconnect {
		if _, err = tx.ExecContext(ctx, "UPDATE ibkr_sync_plans SET revoked=1"); err != nil {
			return errFlexStorage
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM ibkr_sync_receipts"); err != nil {
			return errFlexStorage
		}
		if old.revision == 0 || old.state == "disconnected" {
			return errFlexRevision
		}
	} else {
		key, err := readFlexKey()
		if err != nil {
			return err
		}
		var before, values flexValues
		if edit.migrate {
			values, err = readLegacyFlex()
			if err != nil {
				return err
			}
			if values.Token == "" {
				return errFlexRevision
			}
		} else {
			if old.revision > 0 && old.state != "disconnected" {
				if old.state != "connected" {
					return errFlexLocked
				}
				before, err = old.open(key, s.flex.binding)
				if err != nil {
					return err
				}
			}
			values = before
			if err = values.merge(edit.patch); err != nil {
				return err
			}
		}
		next.state = "connected"
		for _, kind := range flexKinds {
			if values.scopeKey(kind) != before.scopeKey(kind) {
				if _, err = tx.ExecContext(ctx, "DELETE FROM ibkr_sync_receipts WHERE kind=?", kind); err != nil {
					return errFlexStorage
				}
			}
			if values.credentials(kind) == before.credentials(kind) && values.currency(kind) == before.currency(kind) {
				next.verified |= old.verified & flexBit(kind)
			}
		}
		if err := next.seal(key, s.flex.binding, values); err != nil {
			return err
		}
	}
	args := []any{next.revision, next.state, next.format, sql.NullString{String: next.keyID, Valid: next.keyID != ""}, next.nonce, next.ciphertext, next.verified, time.Now().UTC().Format(time.RFC3339Nano)}
	var result sql.Result
	if old.revision == 0 {
		result, err = tx.ExecContext(ctx, `INSERT INTO ibkr_flex_config (id,revision,state,format_version,key_id,nonce,ciphertext,verified,updated_at)
   VALUES (1,?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE id=id`, args...)
	} else {
		result, err = tx.ExecContext(ctx, `UPDATE ibkr_flex_config SET revision=?,state=?,format_version=?,key_id=?,nonce=?,ciphertext=?,verified=?,updated_at=? WHERE id=1 AND revision=?`, append(args, old.revision)...)
	}
	if err != nil {
		return errFlexStorage
	}
	n, err := result.RowsAffected()
	if err != nil {
		return errFlexStorage
	}
	if n != 1 {
		return errFlexRevision
	}
	if tx.Commit() != nil {
		return errFlexStorage
	}
	return nil
}

func (s *Service) TradeArchiveKey(ctx context.Context) string {
	return flexTradeKey(s.currentFlex(ctx).credentials("trades"))
}

func (s *Service) PositionSyncIssue(ctx context.Context) error {
	s.flex.mu.Lock()
	defer s.flex.mu.Unlock()
	snap, err := s.readFlex(ctx)
	if err != nil {
		return err
	}
	if snap.Positions == "" {
		return errFlexUnconfigured
	}
	return nil
}
