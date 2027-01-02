package identity

import (
	"database/sql"
	"errors"
	"time"
)

type Entry struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Enabled  bool   `json:"enabled"`
}

func (a Store) Users() ([]Entry, error) {
	return entries(a.DB.Query("SELECT id,username,enabled FROM users WHERE admin=0 ORDER BY id DESC"))
}

func (a Store) Invites() ([]Entry, error) {
	return entries(a.DB.Query("SELECT i.id,coalesce(u.username,''),i.revoked IS NULL AND i.used_by IS NULL FROM invites i LEFT JOIN users u ON u.id=i.used_by ORDER BY i.id DESC"))
}

func entries(rows *sql.Rows, err error) ([]Entry, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.Username, &e.Enabled); err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	return list, rows.Err()
}

func (a Store) Invite() (string, error) {
	code := randomKey(20)
	if _, err := a.DB.Exec("INSERT INTO invites(digest) VALUES(?)", digest(code)); err != nil {
		return "", err
	}
	return code, nil
}

func (a Store) Revoke(id int64) error {
	return changed(a.DB.Exec("UPDATE invites SET revoked=? WHERE id=? AND revoked IS NULL AND used_by IS NULL", time.Now().Unix(), id))
}

func (a Store) SetEnabled(id int64, enabled bool) error {
	return authTx(a.DB, func(tx *sql.Tx) error {
		if e := changed(tx.Exec("UPDATE users SET enabled=? WHERE id=? AND admin=0", enabled, id)); e != nil {
			return e
		}
		if !enabled {
			if _, e := tx.Exec("UPDATE ibkr_schedule_index SET grant_id='',revision=?,due_at=0 WHERE owner=?", randomKey(24), id); e != nil {
				return e
			}
			_, e := tx.Exec("DELETE FROM sessions WHERE user_id=?", id)
			return e
		}
		return nil
	})
}

// Bootstrap asks for configuration only when the identity database is empty.
func (a Store) Bootstrap(initial func() (string, error)) error {
	var total, admins int
	err := a.DB.QueryRow("SELECT COUNT(*),COUNT(CASE WHEN admin=1 AND enabled=1 AND username='dongyu' THEN 1 END) FROM users").Scan(&total, &admins)
	if err != nil {
		return err
	}
	if total > 0 {
		if admins != 1 {
			return errors.New("身份库缺少管理员，请检查备份")
		}
		return nil
	}
	password, err := initial()
	if err != nil {
		return err
	}
	if !ValidPassword(password) {
		return errors.New("首次启动请设置 ADMIN_PASSWORD（8–64 个字符），已有 SQLite 数据请先运行 migrate-sqlite")
	}
	_, err = a.DB.Exec("INSERT INTO users(username,password,admin,must_change) VALUES('dongyu',?,1,1)", passwordHash(password, randomKey(16)))
	return err
}
