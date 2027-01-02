package review

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// Auto groups share the same ownership constraint and review versions as
// manual groups. A covered group has no member. It retains the user's title
// while the exit belongs to a manual group or has only one lot left.
const (
	automatic     = "auto"
	automaticKept = "auto_kept"
	covered       = "covered"
)

func (g *Group) decodeStatus() {
	if g.Status == automatic || g.Status == automaticKept {
		g.Automatic = true
		g.Kept = g.Status == automaticKept
		g.Status = Active
	}
}
func (g *Group) storedStatus() string {
	if !g.Automatic {
		return g.Status
	}
	if g.Kept {
		return automaticKept
	}
	return automatic
}

// IDs are scoped to an immutable workspace, account and broker execution.
// The digest fits the existing 64-character primary key.
func automaticID(space, ref, account, date string) string {
	b, _ := json.Marshal([]string{space, ref, account, date})
	sum := sha256.Sum256(b)
	return "auto-" + hex.EncodeToString(sum[:28])
}

// BindAutomatic is called under the workspace lock. Never replace a manual
// membership. A NULL owner suppresses suggestions, not grouping of one exit.
func BindAutomatic(ctx context.Context, tx *sql.Tx, space, ref, account, date string) (bool, error) {
	r := Ref(ref)
	if !r.closing || account == "" || date == "" {
		return false, ErrStale
	}
	var owner sql.NullString
	err := tx.QueryRowContext(ctx, "SELECT group_id FROM review_group_members WHERE is_closing=1 AND ref_id=?", r.id).Scan(&owner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if owner.Valid {
		return false, nil
	}
	kept := err == nil
	m, err := ReadMarks(ctx, tx, ref)
	if err != nil {
		return false, err
	}
	tags, err := json.Marshal(m.Tags)
	if err != nil {
		return false, err
	}
	note := ""
	if m.Note != nil {
		note = *m.Note
	}
	id := automaticID(space, ref, account, date)
	status := automatic
	if kept {
		status = automaticKept
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var prior string
	err = tx.QueryRowContext(ctx, "SELECT status FROM review_groups WHERE id=?", id).Scan(&prior)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx, `INSERT INTO review_groups(id,trade_date,account,status,name,note,rating,tags_json,review_version,updated_at,closed_at)
 VALUES (?,?,?,?,'',?,?,?,1,?,'')`, id, date, account, status, note, m.Rating, string(tags), now)
	case err != nil:
		return false, err
	case prior == covered:
		_, err = tx.ExecContext(ctx, `UPDATE review_groups SET status=?,note=?,rating=?,tags_json=?,review_version=review_version+1,updated_at=? WHERE id=?`, status, note, m.Rating, string(tags), now, id)
	default:
		return false, ErrStale
	}
	if err != nil {
		return false, err
	}
	if kept {
		if err = RemoveMember(ctx, tx, ref); err != nil {
			return false, err
		}
	}
	return true, InsertMember(ctx, tx, ref, Member{GroupID: id, Date: date, Account: account})
}

// Do not let a reused execution ID resurrect the title of a deleted exit.
func ForgetAutomatic(ctx context.Context, tx *sql.Tx, space, ref, account, date string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM review_groups WHERE id=? AND status='covered'`, automaticID(space, ref, account, date))
	return err
}

// The legacy exit editor remains available. Updating it invalidates open
// group drafts, exactly like a write through the group endpoint.
func RefreshAutomaticMarks(ctx context.Context, tx *sql.Tx, ref string) error {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT g.id FROM review_group_members m JOIN review_groups g ON m.group_id=g.id
 WHERE m.is_closing=1 AND m.ref_id=? AND g.status IN ('auto','auto_kept')`, Ref(ref).id).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	m, err := ReadMarks(ctx, tx, ref)
	if err != nil {
		return err
	}
	tags, err := json.Marshal(m.Tags)
	if err != nil {
		return err
	}
	note := ""
	if m.Note != nil {
		note = *m.Note
	}
	res, err := tx.ExecContext(ctx, `UPDATE review_groups SET note=?,rating=?,tags_json=?,review_version=review_version+1,updated_at=? WHERE id=?`, note, m.Rating, string(tags), time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	return changed(res)
}
