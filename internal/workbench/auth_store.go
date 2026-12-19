package workbench

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

const authSchema = `
CREATE TABLE users (
 id INTEGER PRIMARY KEY, username TEXT NOT NULL UNIQUE COLLATE NOCASE,
 password TEXT NOT NULL, admin INTEGER NOT NULL DEFAULT 0,
 enabled INTEGER NOT NULL DEFAULT 1, must_change INTEGER NOT NULL DEFAULT 0,
 created INTEGER NOT NULL DEFAULT (unixepoch()),
 CHECK((admin=1 AND username='dongyu' AND enabled=1) OR (admin=0 AND username!='dongyu'))
);
CREATE TABLE invites (
 id INTEGER PRIMARY KEY, digest BLOB UNIQUE NOT NULL, created INTEGER NOT NULL DEFAULT (unixepoch()),
 used_by INTEGER UNIQUE REFERENCES users(id), revoked INTEGER
);
CREATE TABLE sessions (
 digest BLOB PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id), expires INTEGER NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_expiry ON sessions(expires);
PRAGMA user_version=1;`

func randomKey(size int) string {
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func digest(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

var hashSlots = make(chan struct{}, 3)

func passwordHash(password, salt string) string {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	key := argon2.IDKey([]byte(password), []byte(salt), 2, 19*1024, 1, 32)
	return "$argon2id$v=19$m=19456,t=2,p=1$" + base64.RawStdEncoding.EncodeToString([]byte(salt)) + "$" + base64.RawStdEncoding.EncodeToString(key)
}
func matchesPassword(password, stored string) bool {
	parts := strings.Split(stored, "$")
	salt := "dummy"
	if len(parts) == 6 {
		// The first local bootstrap stored the URL-safe salt verbatim.
		if len(parts[4]) == 22 {
			salt = parts[4]
			parts[4] = base64.RawStdEncoding.EncodeToString([]byte(salt))
			stored = strings.Join(parts, "$")
		} else if raw, err := base64.RawStdEncoding.DecodeString(parts[4]); err == nil {
			salt = string(raw)
		}
	}
	return subtle.ConstantTimeCompare([]byte(passwordHash(password, salt)), []byte(stored)) == 1
}

func initialPassword() string {
	if s, ok := os.LookupEnv("ADMIN_PASSWORD"); ok {
		return s
	}
	data, _ := os.ReadFile("data/huikan.env")
	for _, line := range strings.Split(string(data), "\n") {
		if s, ok := strings.CutPrefix(strings.TrimSpace(line), "ADMIN_PASSWORD="); ok {
			return s
		}
	}
	return ""
}

func openIdentity(path, tradePath string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	trade, err := filepath.Abs(tradePath)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		return nil, err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return nil, err
	}
	other, _ := filepath.EvalSymlinks(filepath.Dir(trade))
	if strings.EqualFold(abs, trade) || strings.EqualFold(filepath.Join(dir, filepath.Base(abs)), filepath.Join(other, filepath.Base(trade))) {
		return nil, errors.New("身份库与交易库不能使用相同路径")
	}
	info, err := os.Stat(abs)
	fresh := os.IsNotExist(err)
	var password string
	if fresh {
		password = initialPassword()
		if !validPassword(password) {
			return nil, errors.New("首次启动请在 data/huikan.env 或环境中设置 ADMIN_PASSWORD（8–64 个字符）")
		}
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		f.Close()
	} else if err != nil {
		return nil, err
	}
	if t, e := os.Stat(trade); e == nil && info != nil && os.SameFile(t, info) {
		return nil, errors.New("身份库与交易库不能共用文件")
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=rw&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if fresh {
		err = authTx(db, func(tx *sql.Tx) error {
			if _, e := tx.Exec(authSchema); e != nil {
				return e
			}
			_, e := tx.Exec("INSERT INTO users(username,password,admin,must_change) VALUES('dongyu',?,1,1)", passwordHash(password, randomKey(16)))
			return e
		})
	}
	var ok int
	if err == nil {
		err = db.QueryRow("SELECT 1 FROM users WHERE admin=1 AND enabled=1 AND username='dongyu' AND (SELECT user_version FROM pragma_user_version)=1").Scan(&ok)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("身份库异常或缺少管理员，请检查备份: %w", err)
	}
	return db, nil
}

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

type identity struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	Admin     bool   `json:"admin"`
	Change    bool   `json:"mustChangePassword"`
	Available bool   `json:"workspaceAvailable"`
}

const lifetime = 7 * 24 * time.Hour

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
	if _, err := tx.Exec("DELETE FROM sessions WHERE expires<=unixepoch()"); err != nil {
		return err
	}
	return changed(tx.Exec("INSERT INTO sessions SELECT ?,id,? FROM users WHERE id=? AND enabled=1", digest(key), time.Now().Add(lifetime).Unix(), id))
}
func (a *authServer) register(in authInput, key string) error {
	var id int64
	if err := a.db.QueryRow("SELECT id FROM invites WHERE digest=? AND used_by IS NULL AND revoked IS NULL", digest(in.Invite)).Scan(&id); err != nil {
		return invalidAuth
	}
	hash := passwordHash(in.Password, randomKey(16))
	return authTx(a.db, func(tx *sql.Tx) error {
		res, err := tx.Exec("INSERT INTO users(username,password) VALUES(?,?)", in.Username, hash)
		if err != nil {
			return invalidAuth
		}
		user, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if err = changed(tx.Exec("UPDATE invites SET used_by=? WHERE id=? AND used_by IS NULL AND revoked IS NULL", user, id)); err != nil {
			return err
		}
		return createSession(tx, user, key)
	})
}
func (a *authServer) login(in authInput, key string) error {
	var id int64
	var hash string
	err := a.db.QueryRow("SELECT id,password FROM users WHERE username=? AND enabled=1", in.Username).Scan(&id, &hash)
	if !matchesPassword(in.Password, hash) || err != nil {
		return invalidAuth
	}
	return authTx(a.db, func(tx *sql.Tx) error {
		var current string
		if e := tx.QueryRow("SELECT password FROM users WHERE id=?", id).Scan(&current); e != nil || current != hash {
			return invalidAuth
		}
		return createSession(tx, id, key)
	})
}
