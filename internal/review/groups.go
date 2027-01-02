package review

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	Active    = "active"
	Suspended = "suspended"
	Dissolved = "dissolved"
)

type Group struct {
	Automatic bool     `json:"automatic,omitempty"`
	Kept      bool     `json:"keepSingle,omitempty"`
	LotIDs    []string `json:"lotIds,omitempty"`
	ID        string   `json:"id"`
	Date      string   `json:"date"`
	Account   string   `json:"account"`
	Status    string   `json:"status"`
	Name      string   `json:"name"`
	Note      string   `json:"note"`
	Rating    string   `json:"rating"`
	Tags      []Tag    `json:"tags"`
	Version   int64    `json:"reviewVersion"`
	Members   []string `json:"members"`
	ClosedAt  string   `json:"closedAt,omitempty"`
}

// Members identify indivisible exits. LotIDs enumerate the flat membership
// of the transaction, never another group or a computed subtotal.
func (g *Group) ValidSize() bool {
	if g.Automatic {
		return len(g.Members) == 1 && strings.HasPrefix(g.Members[0], "close:") && g.Account != ""
	}
	return len(g.Members) >= 2
}

type Member struct{ GroupID, Date, Account string }
type Book struct {
	Groups  map[string]*Group
	Members map[string]Member
	Pending map[string]*Pending
}

func Ref(key string) Reference {
	if id, ok := strings.CutPrefix(key, "close:"); ok {
		return ReferenceFor("", id)
	}
	return ReferenceFor(strings.TrimPrefix(key, "trade:"), "")
}
func (r Reference) Key() string {
	if r.closing {
		return "close:" + r.id
	}
	return "trade:" + r.id
}

// ActiveGroups reads active automatic and confirmed groups for the transaction list. Keep the
// full texts out of the member query, including for large multi-lot groups.
func ActiveGroups(ctx context.Context, tx *sql.Tx) ([]*Group, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,trade_date,account,name,note,rating,tags_json,review_version,status
 FROM review_groups WHERE status IN ('active','auto','auto_kept') ORDER BY trade_date DESC,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []*Group{}
	byID := make(map[string]*Group)
	for rows.Next() {
		g := &Group{}
		var tags []byte
		if err := rows.Scan(&g.ID, &g.Date, &g.Account, &g.Name, &g.Note, &g.Rating, &tags, &g.Version, &g.Status); err != nil {
			return nil, err
		}
		g.decodeStatus()
		if err := json.Unmarshal(tags, &g.Tags); err != nil {
			return nil, err
		}
		byID[g.ID] = g
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil || len(groups) == 0 {
		return groups, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT group_id,is_closing,ref_id,trade_date,account
 FROM review_group_members WHERE group_id IS NOT NULL ORDER BY is_closing DESC,ref_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, date, account string
		var ref Reference
		if err := rows.Scan(&id, &ref.closing, &ref.id, &date, &account); err != nil {
			return nil, err
		}
		if g := byID[id]; g != nil {
			if g.Date != date || g.Account != account {
				return nil, ErrStale
			}
			g.Members = append(g.Members, ref.Key())
		}
	}
	return groups, rows.Err()
}

// ReadBook is limited to one review day. History remains readable even after
// the underlying closing or its last lot has disappeared.
func ReadBook(ctx context.Context, tx *sql.Tx, date string) (*Book, error) {
	b := &Book{map[string]*Group{}, map[string]Member{}, map[string]*Pending{}}
	rows, err := tx.QueryContext(ctx, `SELECT id,account,status,name,note,rating,tags_json,review_version,closed_at
 FROM review_groups WHERE trade_date=? AND status<>'covered' ORDER BY id`, date)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		g := &Group{Date: date, Members: []string{}}
		var tags []byte
		if err := rows.Scan(&g.ID, &g.Account, &g.Status, &g.Name, &g.Note, &g.Rating, &tags, &g.Version, &g.ClosedAt); err != nil {
			return nil, err
		}
		g.decodeStatus()
		if err := json.Unmarshal(tags, &g.Tags); err != nil {
			return nil, err
		}
		b.Groups[g.ID] = g
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT is_closing,ref_id,account,COALESCE(group_id,'') FROM review_group_members WHERE trade_date=? ORDER BY is_closing DESC,ref_id`, date)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ref Reference
		m := Member{Date: date}
		if err := rows.Scan(&ref.closing, &ref.id, &m.Account, &m.GroupID); err != nil {
			return nil, err
		}
		b.Members[ref.Key()] = m
		if m.GroupID != "" {
			g := b.Groups[m.GroupID]
			if g == nil || g.Status == Dissolved || g.Account != m.Account {
				return nil, errors.New("复盘成员与原组不一致")
			}
			g.Members = append(g.Members, ref.Key())
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return b, readPending(ctx, tx, b, date)
}

func CreateGroup(ctx context.Context, tx *sql.Tx, date, account string) (string, error) {
	id, err := NewID()
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO review_groups(id,trade_date,account,status,name,note,rating,tags_json,review_version,updated_at,closed_at)
 VALUES (?,?,?,'active','','','','[]',1,?,'')`, id, date, account, time.Now().UTC().Format(time.RFC3339Nano))
	return id, err
}

func SetStatus(ctx context.Context, tx *sql.Tx, g *Group, status string) error {
	if status == g.Status {
		return nil
	}
	if g.Status == Dissolved {
		return ErrStale
	}
	if g.Automatic {
		if status != Dissolved {
			return ErrStale
		}
		status = covered
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	closed := ""
	if status == Dissolved {
		closed = now
	}
	res, err := tx.ExecContext(ctx, `UPDATE review_groups SET status=?,updated_at=?,closed_at=? WHERE id=? AND status=? AND review_version=?`, status, now, closed, g.ID, g.storedStatus(), g.Version)
	if err != nil {
		return err
	}
	if err = changed(res); err != nil {
		return err
	}
	g.Status, g.ClosedAt = status, closed
	return nil
}

func changed(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrStale
	}
	return nil
}

func RemoveMember(ctx context.Context, tx *sql.Tx, key string) error {
	r := Ref(key)
	_, err := tx.ExecContext(ctx, `DELETE FROM review_group_members WHERE is_closing=? AND ref_id=?`, r.closing, r.id)
	return err
}

// A plain insert ensures a caller cannot silently take over a different group.
func InsertMember(ctx context.Context, tx *sql.Tx, key string, m Member) error {
	r := Ref(key)
	_, err := tx.ExecContext(ctx, `INSERT INTO review_group_members (is_closing,ref_id,trade_date,account,group_id) VALUES (?,?,?,?,NULLIF(?,''))`, r.closing, r.id, m.Date, m.Account, m.GroupID)
	return err
}

type GroupPatch struct {
	Name *string `json:"name"`
	Patch
}

func (p GroupPatch) Apply(g *Group) error {
	if p.Name != nil {
		name := strings.TrimSpace(*p.Name)
		if utf8.RuneCountInString(name) > 60 {
			return errors.New("组名最多 60 个字")
		}
		g.Name = name
		if p.Note == nil && p.Tags == nil && p.Rating == nil {
			return nil
		}
	}
	c, err := p.Patch.Normalize()
	if err != nil {
		return err
	}
	if c.note != nil {
		g.Note = *c.note
	}
	if c.rating != nil {
		g.Rating = *c.rating
	}
	if c.tags != nil {
		g.Tags = slices.Clone(c.tags)
	}
	return nil
}

func SaveGroup(ctx context.Context, tx *sql.Tx, g *Group) error {
	tags, err := json.Marshal(g.Tags)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE review_groups SET name=?,note=?,rating=?,tags_json=?,updated_at=?,review_version=review_version+1
 WHERE id=? AND review_version=? AND status=?`, g.Name, g.Note, g.Rating, string(tags), time.Now().UTC().Format(time.RFC3339Nano), g.ID, g.Version, g.storedStatus())
	if err != nil {
		return err
	}
	if err = changed(res); err != nil {
		return err
	}
	g.Version++
	return nil
}
