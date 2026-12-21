package workbench

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed web/auth.html
var authHTML []byte

//go:embed web/session.js
var sessionJS []byte

type authInput struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Confirm  string `json:"confirm"`
	Invite   string `json:"invite"`
	ID       int64  `json:"id"`
	Enabled  *bool  `json:"enabled"`
}
type authServer struct {
	db       *sql.DB
	next     http.Handler
	origin   *url.URL
	mu       sync.Mutex
	minute   int64
	attempts map[string]int
}

func parseOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || raw != u.Scheme+"://"+u.Host ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))) {
		return nil, errors.New("APP_ORIGIN 需要公网 HTTPS 或本机 HTTP 来源，不含路径")
	}
	return u, nil
}
func (a *authServer) limited(addr, user string) bool {
	host, _, _ := net.SplitHostPort(addr)
	a.mu.Lock()
	defer a.mu.Unlock()
	if minute := time.Now().Unix() / 60; minute != a.minute || a.attempts == nil {
		a.minute = minute
		a.attempts = map[string]int{}
	}
	ipKey, userKey := "ip:"+host, "user:"+strings.ToLower(user)
	if a.attempts[ipKey] >= 60 || a.attempts[userKey] >= 12 || len(a.attempts) > 20000 {
		return true
	}
	a.attempts[ipKey]++
	a.attempts[userKey]++
	return false
}

// Browsers share cookies across ports. Keep local and Docker sessions independent.
func (a *authServer) cookieName() string {
	if port := a.origin.Port(); port != "" {
		return "huikan_session_" + port
	}
	return "huikan_session"
}
func (a *authServer) cookie(w http.ResponseWriter, key string) {
	age := int(lifetime.Seconds())
	if key == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: a.cookieName(), Value: key, MaxAge: age, Path: "/", HttpOnly: true, Secure: a.origin.Scheme == "https", SameSite: http.SameSiteLaxMode})
}
func readAuth(w http.ResponseWriter, r *http.Request) (authInput, bool) {
	var in authInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if dec.Decode(&in) != nil {
		writeError(w, 400, "请检查填写内容")
		return in, false
	}
	in.Username = strings.TrimSpace(in.Username)
	in.Invite = strings.TrimSpace(in.Invite)
	return in, true
}

var validName = regexp.MustCompile(`^[a-zA-Z0-9_\p{Han}-]{2,32}$`)

func validPassword(s string) bool {
	n := utf8.RuneCountInString(s)
	return n >= 8 && n <= 64 && strings.TrimSpace(s) != ""
}
func validNew(in authInput) bool {
	return validPassword(in.Password) && in.Password == in.Confirm
}
func (a *authServer) enter(w http.ResponseWriter, r *http.Request) {
	in, ok := readAuth(w, r)
	if !ok {
		return
	}
	if a.limited(r.RemoteAddr, in.Username) {
		writeError(w, 429, "尝试次数过多，请稍后再试")
		return
	}
	key := randomKey(32)
	if r.URL.Path == "/api/auth/register" {
		if !validName.MatchString(in.Username) || strings.EqualFold(in.Username, "dongyu") || !validNew(in) || in.Invite == "" || a.register(in, key) != nil {
			writeError(w, 400, "注册失败，请检查邀请码、用户名及两次密码")
			return
		}
	} else if a.login(in, key) != nil {
		writeError(w, 401, "用户名或密码错误，或账号不可用")
		return
	}
	a.cookie(w, key)
	w.WriteHeader(204)
}
func (a *authServer) changePassword(w http.ResponseWriter, r *http.Request, u identity) {
	in, ok := readAuth(w, r)
	if !ok {
		return
	}
	var old string
	if !u.Change || !validNew(in) || a.db.QueryRow("SELECT password FROM users WHERE id=?", u.ID).Scan(&old) != nil || matchesPassword(in.Password, old) {
		writeError(w, 400, "请两次输入相同且不同于初始密码的新密码")
		return
	}
	hash := passwordHash(in.Password, randomKey(16))
	err := authTx(a.db, func(tx *sql.Tx) error {
		if e := changed(tx.Exec("UPDATE users SET password=?,must_change=0 WHERE id=? AND password=? AND must_change=1", hash, u.ID, old)); e != nil {
			return e
		}
		_, e := tx.Exec("DELETE FROM sessions WHERE user_id=?", u.ID)
		return e
	})
	if err != nil {
		writeError(w, 409, "修改失败，请重新登录")
		return
	}
	a.cookie(w, "")
	w.WriteHeader(204)
}

func (a *authServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	p := r.URL.Path
	get := r.Method == "GET"
	post := r.Method == "POST"
	if get && p == "/api/health" {
		writeJSON(w, 200, map[string]string{"status": "ok"})
		return
	}
	if !strings.EqualFold(r.Host, a.origin.Host) || (!get && r.Method != "HEAD" && r.Header.Get("Origin") != a.origin.String()) {
		writeError(w, 403, "请求来源不匹配")
		return
	}
	if get && p == "/assets/session.js" {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(sessionJS)
		return
	}
	if post && (p == "/api/auth/login" || p == "/api/auth/register") {
		a.enter(w, r)
		return
	}
	var u identity
	var key string
	if c, err := r.Cookie(a.cookieName()); err == nil {
		key = c.Value
		err = a.db.QueryRow(`SELECT u.id,u.username,u.admin,u.must_change FROM sessions s JOIN users u ON u.id=s.user_id
 WHERE s.digest=? AND s.expires>unixepoch() AND u.enabled=1`, digest(key)).Scan(&u.ID, &u.Username, &u.Admin, &u.Change)
		if err != nil && err != sql.ErrNoRows {
			writeError(w, 503, "暂时无法验证身份")
			return
		}
	}
	page := func() { w.Header().Set("Content-Type", "text/html; charset=utf-8"); w.Write(authHTML) }
	if get && (p == "/login" || p == "/register") {
		if u.ID != 0 {
			http.Redirect(w, r, "/", 303)
		} else {
			page()
		}
		return
	}
	if u.ID == 0 {
		if get && (p == "/" || p == "/index.html" || p == "/admin") {
			http.Redirect(w, r, "/login", 303)
		} else {
			writeError(w, 401, "请重新登录")
		}
		return
	}
	u.Available = u.Admin && !u.Change
	if get && p == "/api/me" {
		writeJSON(w, 200, u)
		return
	}
	if post && p == "/api/auth/logout" {
		if _, err := a.db.Exec("DELETE FROM sessions WHERE digest=?", digest(key)); err != nil {
			writeError(w, 503, "退出失败")
			return
		}
		a.cookie(w, "")
		w.WriteHeader(204)
		return
	}
	if post && p == "/api/auth/change-password" {
		a.changePassword(w, r, u)
		return
	}
	if !u.Available {
		if get && (p == "/" || p == "/index.html") {
			page()
		} else {
			writeError(w, 403, "无访问权限")
		}
		return
	}
	if get && p == "/admin" {
		page()
		return
	}
	if strings.HasPrefix(p, "/api/admin/") {
		a.manage(w, r)
		return
	}
	a.next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), researchOwner{}, u.ID)))
}

func (a *authServer) manage(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if r.Method == "GET" {
		var query string
		switch p {
		case "/api/admin/users":
			query = "SELECT id,username,enabled FROM users WHERE admin=0 ORDER BY id DESC"
		case "/api/admin/invites":
			query = "SELECT i.id,coalesce(u.username,''),i.revoked IS NULL AND i.used_by IS NULL FROM invites i LEFT JOIN users u ON u.id=i.used_by ORDER BY i.id DESC"
		default:
			http.NotFound(w, r)
			return
		}
		rows, err := a.db.Query(query)
		if err != nil {
			writeError(w, 500, "读取失败")
			return
		}
		defer rows.Close()
		list := []map[string]any{}
		for rows.Next() {
			var id int64
			var name string
			var active bool
			if rows.Scan(&id, &name, &active) != nil {
				writeError(w, 500, "读取失败")
				return
			}
			list = append(list, map[string]any{"id": id, "username": name, "enabled": active})
		}
		if rows.Err() != nil {
			writeError(w, 500, "读取失败")
			return
		}
		writeJSON(w, 200, list)
		return
	}
	if r.Method != "POST" {
		methodNotAllowed(w, "GET", "POST")
		return
	}
	if p == "/api/admin/invites" {
		code := randomKey(20)
		if _, err := a.db.Exec("INSERT INTO invites(digest) VALUES(?)", digest(code)); err != nil {
			writeError(w, 500, "创建失败")
			return
		}
		writeJSON(w, 201, map[string]string{"invite": code})
		return
	}
	in, ok := readAuth(w, r)
	if !ok {
		return
	}
	var err error
	switch {
	case p == "/api/admin/invites/revoke":
		err = changed(a.db.Exec("UPDATE invites SET revoked=unixepoch() WHERE id=? AND revoked IS NULL AND used_by IS NULL", in.ID))
	case p == "/api/admin/users" && in.Enabled != nil:
		err = authTx(a.db, func(tx *sql.Tx) error {
			if e := changed(tx.Exec("UPDATE users SET enabled=? WHERE id=? AND admin=0", *in.Enabled, in.ID)); e != nil {
				return e
			}
			if !*in.Enabled {
				_, e := tx.Exec("DELETE FROM sessions WHERE user_id=?", in.ID)
				return e
			}
			return nil
		})
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeError(w, 409, "无法执行该操作，请刷新后重试")
		return
	}
	w.WriteHeader(204)
}

// Signed-in workspace identity shared by user-scoped tools.
type researchOwner struct{}
