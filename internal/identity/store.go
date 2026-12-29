package identity

import (
	"database/sql"

	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func authTx(db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type Store struct{ DB *sql.DB }

type Session struct {
	folder    string
	Guest     bool   `json:"guest,omitempty"`
	Demo      bool   `json:"demo"`
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	Admin     bool   `json:"admin"`
	Change    bool   `json:"mustChangePassword"`
	Available bool   `json:"workspaceAvailable"`
}

const Lifetime = 7 * 24 * time.Hour

var invalidAuth = errors.New("无效的账号或凭证")

func changed(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return invalidAuth
	}
	return nil
}

func createSession(tx *sql.Tx, id int64, key string) error {
	if _, err := tx.Exec("DELETE FROM sessions WHERE expires<=?", time.Now().Unix()); err != nil {
		return err
	}
	return changed(tx.Exec("INSERT INTO sessions SELECT ?,id,? FROM users WHERE id=? AND enabled=1", digest(key), time.Now().Add(Lifetime).Unix(), id))
}

var validName = regexp.MustCompile(`^[a-zA-Z0-9_\p{Han}-]{2,32}$`)

func (a Store) Register(username, password, invite string) (string, error) {
	if !validName.MatchString(username) || strings.EqualFold(username, "dongyu") || !ValidPassword(password) || invite == "" {
		return "", invalidAuth
	}
	key := randomKey(32)
	var id int64
	if err := a.DB.QueryRow("SELECT id FROM invites WHERE digest=? AND used_by IS NULL AND revoked IS NULL", digest(invite)).Scan(&id); err != nil {
		return "", invalidAuth
	}
	hash := passwordHash(password, randomKey(16))
	err := authTx(a.DB, func(tx *sql.Tx) error {
		res, err := tx.Exec("INSERT INTO users(username,password) VALUES(?,?)", username, hash)
		if err != nil {
			return invalidAuth
		}
		user, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO workspaces(owner) VALUES(?)", user); err != nil {
			return err
		}
		if err = changed(tx.Exec("UPDATE invites SET used_by=? WHERE id=? AND used_by IS NULL AND revoked IS NULL", user, id)); err != nil {
			return err
		}
		return createSession(tx, user, key)
	})
	if err != nil {
		return "", err
	}
	return key, nil
}

func (a Store) Login(username, password string) (string, error) {
	key := randomKey(32)
	var id int64
	var hash string
	err := a.DB.QueryRow("SELECT id,password FROM users WHERE username=? AND enabled=1", username).Scan(&id, &hash)
	if !matchesPassword(password, hash) || err != nil {
		return "", invalidAuth
	}
	err = authTx(a.DB, func(tx *sql.Tx) error {
		var current string
		if e := tx.QueryRow("SELECT password FROM users WHERE id=?", id).Scan(&current); e != nil || current != hash {
			return invalidAuth
		}
		return createSession(tx, id, key)
	})
	if err != nil {
		return "", err
	}
	return key, nil
}

func (u Session) Scope() string {
	if u.Guest {
		return "guest"
	}
	return strconv.FormatInt(u.ID, 10) + "-" + strconv.FormatBool(u.Demo)
}

func (u Session) MemberFolder() string {
	if !u.Available || u.Admin || u.Guest || u.Change || u.ID <= 0 {
		return ""
	}
	return u.folder
}

func (a Store) Resolve(key string) (Session, error) {
	var u Session
	err := a.DB.QueryRow(`SELECT u.id,u.username,u.admin,u.must_change,COALESCE(w.folder,''),COALESCE(w.demo,0) FROM sessions s JOIN users u ON u.id=s.user_id LEFT JOIN workspaces w ON w.owner=u.id
 WHERE s.digest=? AND s.expires>? AND u.enabled=1`, digest(key), time.Now().Unix()).Scan(&u.ID, &u.Username, &u.Admin, &u.Change, &u.folder, &u.Demo)
	if err != nil {
		return Session{}, err
	}
	u.Available = !u.Change && (u.Admin || u.folder != "")
	return u, nil
}

func (a Store) Logout(key string) error {
	_, err := a.DB.Exec("DELETE FROM sessions WHERE digest=?", digest(key))
	return err
}

func (a Store) Switch(u Session) error {
	if u.MemberFolder() == "" {
		return invalidAuth
	}
	return changed(a.DB.Exec("UPDATE workspaces SET demo=1-demo WHERE owner=? AND demo=? AND folder=?", u.ID, u.Demo, u.folder))
}

var ErrPassword = errors.New("无效的新密码")

func (a Store) ChangePassword(u Session, password string) error {
	var old string
	if !u.Change || !ValidPassword(password) || a.DB.QueryRow("SELECT password FROM users WHERE id=?", u.ID).Scan(&old) != nil || matchesPassword(password, old) {
		return ErrPassword
	}
	hash := passwordHash(password, randomKey(16))
	return authTx(a.DB, func(tx *sql.Tx) error {
		if e := changed(tx.Exec("UPDATE users SET password=?,must_change=0 WHERE id=? AND password=? AND must_change=1", hash, u.ID, old)); e != nil {
			return e
		}
		_, e := tx.Exec("DELETE FROM sessions WHERE user_id=?", u.ID)
		return e
	})
}
