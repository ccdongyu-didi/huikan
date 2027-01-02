package review

import (
	"context"
	"database/sql"
	"encoding/json"
)

// Marks preserves the distinction between a missing and explicitly cleared note.
type Marks struct {
	Note   *string `json:"note,omitempty"`
	Rating string  `json:"rating,omitempty"`
	Tags   []Tag   `json:"tags,omitempty"`
}

func (m Marks) Empty() bool { return m.Note == nil && m.Rating == "" && len(m.Tags) == 0 }
func (m Marks) Restore(ctx context.Context, tx *sql.Tx, key string) error {
	return (Change{note: m.Note, rating: &m.Rating, tags: m.Tags}).Apply(ctx, tx, Ref(key))
}
func ReadMarks(ctx context.Context, tx *sql.Tx, key string) (Marks, error) {
	r := Ref(key)
	var m Marks
	var tags []byte
	err := tx.QueryRowContext(ctx, `SELECT
 (SELECT review_note FROM closing_notes WHERE ref_id=? AND ?=1),
 COALESCE((SELECT rating FROM trade_ratings WHERE ref_id=? AND is_closing=?),''),
 COALESCE((SELECT tags_json FROM trade_tags WHERE ref_id=? AND is_closing=?),'[]')`, r.id, r.closing, r.id, r.closing, r.id, r.closing).Scan(&m.Note, &m.Rating, &tags)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(tags, &m.Tags)
}

type Details struct {
	Reason          string `json:"reason"`
	Account         string `json:"account"`
	ArchiveDate     string `json:"archiveDate,omitempty"`
	Previous        *Marks `json:"previous,omitempty"`
	KeptSingle      bool   `json:"keptSingle,omitempty"`
	OriginalVersion int64  `json:"originalVersion,omitempty"`
}
type Pending struct {
	ID            string `json:"pendingId"`
	Kind          string `json:"kind"`
	OriginalDate  string `json:"originalDate"`
	Date          string `json:"ledgerDate"`
	OriginalRef   string `json:"originalRef"`
	Ref           string `json:"candidateRef,omitempty"`
	GroupID       string `json:"groupId,omitempty"`
	Phase         string `json:"phase"`
	MaskedRow     string `json:"-"`
	MaskedVersion int64  `json:"-"`
	Details
}

func (p Pending) Open() bool { return p.Phase != "resolved" && p.Phase != "notice" }

func readPending(ctx context.Context, tx *sql.Tx, b *Book, date string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,kind,original_date,target_date,original_ref,candidate_ref,group_id,phase,COALESCE(masked_row,''),COALESCE(masked_version,0),details
 FROM review_group_pending WHERE original_date=? OR (target_date=? AND phase NOT IN ('notice','resolved')) ORDER BY id`, date, date)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p Pending
		var raw []byte
		if err := rows.Scan(&p.ID, &p.Kind, &p.OriginalDate, &p.Date, &p.OriginalRef, &p.Ref, &p.GroupID, &p.Phase, &p.MaskedRow, &p.MaskedVersion, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &p.Details); err != nil {
			return err
		}
		b.Pending[p.ID] = &p
	}
	return rows.Err()
}
func SavePending(ctx context.Context, tx *sql.Tx, p *Pending) error {
	raw, err := json.Marshal(p.Details)
	if err != nil {
		return err
	}
	if p.ID == "" {
		p.ID, err = NewID()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO review_group_pending(id,kind,original_date,target_date,original_ref,candidate_ref,group_id,phase,masked_row,masked_version,details)
 VALUES(?,?,?,?,?,?,?,?,NULLIF(?,''),?,?)`, p.ID, p.Kind, p.OriginalDate, p.Date, p.OriginalRef, p.Ref, p.GroupID, p.Phase, p.MaskedRow, p.MaskedVersion, string(raw))
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE review_group_pending SET target_date=?,candidate_ref=?,phase=?,details=? WHERE id=?`, p.Date, p.Ref, p.Phase, string(raw), p.ID)
	}
	return err
}

// Evidence-only changes can touch a saved decision even when the importer
// reports zero new closings or the old execution is no longer in the archive.
func SavedRefs(ctx context.Context, tx *sql.Tx) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT CASE WHEN is_closing=1 THEN CONCAT('close:',ref_id) ELSE CONCAT('trade:',ref_id) END,trade_date FROM review_group_members
 UNION SELECT candidate_ref,target_date FROM review_group_pending WHERE candidate_ref<>'' AND phase NOT IN ('resolved','notice')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, date string
		if err := rows.Scan(&id, &date); err != nil {
			return nil, err
		}
		out[id] = date
	}
	return out, rows.Err()
}

// MarkedRefs avoids one lookup per inserted lot when importing long histories.
func MarkedRefs(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT is_closing,ref_id FROM trade_tags UNION SELECT is_closing,ref_id FROM trade_ratings UNION SELECT 1,ref_id FROM closing_notes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var r Reference
		if err := rows.Scan(&r.closing, &r.id); err != nil {
			return nil, err
		}
		out[r.Key()] = true
	}
	return out, rows.Err()
}

func KeepSingle(ctx context.Context, tx *sql.Tx, ref string) error {
	r := Ref(ref)
	_, err := tx.ExecContext(ctx, "UPDATE review_group_members SET group_id=NULL WHERE is_closing=? AND ref_id=?", r.closing, r.id)
	return err
}

// ReleaseBatchMask is used only after the masked raw note has been replaced
// with a new, explicit batch note. Resolving the notice never calls this.
func ReleaseBatchMask(ctx context.Context, tx *sql.Tx, id string, version int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE review_group_pending SET masked_row=NULL,masked_version=NULL WHERE masked_row=? AND masked_version=?", id, version)
	return err
}
