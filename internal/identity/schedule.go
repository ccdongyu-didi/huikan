package identity

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrScheduleChanged = errors.New("授权或工作空间已变化，请刷新后重新确认")

// A Schedule is resolved from identity data, never from the request body.
type Schedule struct {
	Owner        int64
	ID, Revision string
	space        string
	Due          int64
}

func (g Schedule) Folder() string {
	if g.space == "trades" {
		return ""
	}
	return g.space
}

func (g Schedule) Administrator() bool { return g.space == "trades" }
func (g Schedule) Space() string       { return g.space }

func (s Store) ScheduleFor(ctx context.Context, u Session) (Schedule, error) {
	key := u.MemberFolder()
	if u.Admin {
		key = "trades"
	}
	if u.Demo || u.Guest || u.Change || !u.Available || key == "" {
		return Schedule{}, ErrScheduleChanged
	}
	g := Schedule{space: key, Owner: u.ID}
	err := s.DB.QueryRowContext(ctx, "SELECT grant_id, revision, due_at FROM ibkr_schedule_index WHERE space_key=? AND owner=?", key, u.ID).Scan(&g.ID, &g.Revision, &g.Due)
	if err == sql.ErrNoRows {
		return g, nil
	}
	return g, err
}

// The workspace plan has already committed. A failed compare-and-swap leaves
// that candidate unreachable, without disturbing a concurrently selected plan.
func (s Store) ChangeSchedule(ctx context.Context, g Schedule, id string, due int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var admin, demo bool
	var folder string
	err = tx.QueryRowContext(ctx, `SELECT u.admin,COALESCE(w.folder,''),COALESCE(w.demo,0) FROM users u LEFT JOIN workspaces w ON u.id=w.owner WHERE u.id=? AND u.enabled=1 AND u.must_change=0`, g.Owner).Scan(&admin, &folder, &demo)
	if err == sql.ErrNoRows {
		return ErrScheduleChanged
	}
	if err != nil {
		return err
	}
	if admin != g.Administrator() || !admin && (demo || folder == "" || folder != g.space) {
		return ErrScheduleChanged
	}
	var result sql.Result
	if g.Revision == "" {
		result, err = tx.ExecContext(ctx, "INSERT INTO ibkr_schedule_index(space_key,owner,grant_id,revision,due_at) VALUES (?,?,?,?,?)", g.space, g.Owner, id, randomKey(24), due)
	} else {
		result, err = tx.ExecContext(ctx, "UPDATE ibkr_schedule_index SET grant_id=?,revision=?,due_at=? WHERE space_key=? AND owner=? AND revision=?", id, randomKey(24), due, g.space, g.Owner, g.Revision)
	}
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return ErrScheduleChanged
	}
	return tx.Commit()
}

const eligibleSchedule = ` FROM ibkr_schedule_index i JOIN users u ON u.id=i.owner LEFT JOIN workspaces w ON w.owner=i.owner
 WHERE u.enabled=1 AND u.must_change=0 AND i.grant_id<>'' AND ((u.admin=1 AND i.space_key='trades') OR (u.admin=0 AND i.space_key=w.folder AND i.space_key<>'trades')) `

func (s Store) CheckSchedule(ctx context.Context, g Schedule) error {
	var one int
	return s.DB.QueryRowContext(ctx, "SELECT 1"+eligibleSchedule+"AND i.space_key=? AND i.owner=? AND i.grant_id=? AND i.revision=?", g.space, g.Owner, g.ID, g.Revision).Scan(&one)
}

func (s Store) DueSchedules(ctx context.Context, now time.Time) ([]Schedule, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT i.space_key,i.owner,i.grant_id,i.revision,i.due_at"+eligibleSchedule+"AND i.due_at<=? ORDER BY i.due_at,i.space_key LIMIT 64", now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Schedule
	for rows.Next() {
		var g Schedule
		if err = rows.Scan(&g.space, &g.Owner, &g.ID, &g.Revision, &g.Due); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s Store) MoveSchedule(ctx context.Context, g Schedule, due int64) error {
	return changed(s.DB.ExecContext(ctx, `UPDATE ibkr_schedule_index SET due_at=? WHERE space_key=? AND owner=? AND grant_id=? AND revision=? AND due_at=?`, due, g.space, g.Owner, g.ID, g.Revision, g.Due))
}

func (s Store) ClearSchedule(ctx context.Context, g Schedule) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE ibkr_schedule_index SET grant_id='',revision=?,due_at=0 WHERE space_key=? AND owner=? AND revision=?`, randomKey(24), g.space, g.Owner, g.Revision)
	return err
}

// ResetSchedules runs offline, after the final restore, before startup.
func (s Store) ResetSchedules(space string) error {
	_, err := s.DB.Exec(`UPDATE ibkr_schedule_index SET grant_id='',revision=?,due_at=0 WHERE (?='all' OR space_key=?)`, randomKey(24), space, space)
	if err != nil {
		return err
	}
	var active int
	err = s.DB.QueryRow(`SELECT COUNT(*) FROM ibkr_schedule_index WHERE (?='all' OR space_key=?) AND (grant_id<>'' OR due_at<>0)`, space, space).Scan(&active)
	if err != nil {
		return err
	}
	if active != 0 {
		return ErrScheduleChanged
	}
	return nil
}
