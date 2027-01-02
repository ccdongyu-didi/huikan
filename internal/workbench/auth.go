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
	"strings"
	"sync"
	"time"

	authpolicy "huikan/internal/identity"
)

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
type workspaceIdentity struct{}

type identity = authpolicy.Session

func (a *authServer) identities() authpolicy.Store { return authpolicy.Store{DB: a.db} }

type authServer struct {
	schedule    *scheduler
	guestAgents guestAgentPool
	usage       *usageAPI
	members     *memberStore
	db          *sql.DB
	next        http.Handler
	origin      *url.URL
	mu          sync.Mutex
	minute      int64
	attempts    map[string]int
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
	age := int(authpolicy.Lifetime.Seconds())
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

func (a *authServer) enter(w http.ResponseWriter, r *http.Request) {
	in, ok := readAuth(w, r)
	if !ok {
		return
	}
	if a.limited(r.RemoteAddr, in.Username) {
		writeError(w, 429, "尝试次数过多，请稍后再试")
		return
	}
	var key string
	var err error
	if r.URL.Path == "/api/auth/register" {
		if in.Password == in.Confirm {
			key, err = a.identities().Register(in.Username, in.Password, in.Invite)
		}
		if err != nil || key == "" {
			writeError(w, 400, "注册失败，请检查邀请码、用户名及两次密码")
			return
		}
	} else if key, err = a.identities().Login(in.Username, in.Password); err != nil {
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
	err := authpolicy.ErrPassword
	if in.Password == in.Confirm {
		err = a.identities().ChangePassword(u, in.Password)
	}
	if errors.Is(err, authpolicy.ErrPassword) {
		writeError(w, 400, "请两次输入相同且不同于初始密码的新密码")
		return
	}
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
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if a.db != nil && a.db.PingContext(ctx) != nil {
			writeError(w, 503, "数据库暂时不可用")
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ok"})
		return
	}
	if !strings.EqualFold(r.Host, a.origin.Host) || (!get && r.Method != "HEAD" && r.Header.Get("Origin") != a.origin.String()) {
		writeError(w, 403, "请求来源不匹配")
		return
	}
	if p == "/telemetry/guest" {
		a.usage.ingest(w, r)
		return
	}
	if get && p == "/assets/session.js" {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(sessionJS)
		return
	}
	// This namespace never resolves or replaces a browser's signed-in session.
	if p == "/guest" || strings.HasPrefix(p, "/guest/") {
		http.StripPrefix("/guest", http.HandlerFunc(a.serveGuest)).ServeHTTP(w, r)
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
		u, err = a.identities().Resolve(key)
		if err != nil && err != sql.ErrNoRows {
			writeError(w, 503, "暂时无法验证身份")
			return
		}
	}
	page := func(content []byte) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(content)
	}
	if get && (p == "/login" || p == "/register") {
		if u.ID != 0 {
			http.Redirect(w, r, "/", 303)
		} else {
			page(authHTML)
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

	if scope := r.Header.Get("X-Workspace"); scope != "" && scope != u.Scope() {
		w.Header().Set("X-Workspace-Changed", "1")
		writeError(w, 409, "工作台已切换，请刷新")
		return
	}
	if get && p == "/api/me" {
		writeJSON(w, 200, u)
		return
	}
	if post && p == "/api/auth/logout" {
		if err := a.identities().Logout(key); err != nil {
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
			page(authHTML)
		} else {
			writeError(w, 403, "无访问权限")
		}
		return
	}
	if p == tradeViewPath && !checkViewRequest(w, r, u) {
		return
	}
	if p == groupsPath {
		if !checkReviewScope(w, r, u) {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPut && r.Method != http.MethodPatch {
			methodNotAllowed(w, "GET", "PUT", "PATCH")
			return
		}
		if !get && len(r.Header.Values("Origin")) != 1 {
			writeError(w, 403, "请求来源不匹配")
			return
		}
	}
	if !get && flexEndpoint(p) && (len(r.Header.Values("X-Workspace")) != 1 || r.Header.Get("X-Workspace") == "") {
		writeError(w, 403, "请刷新工作台后重新操作")
		return
	}
	if a.schedule != nil && (p == schedulePath || p == "/api/ibkr/flex-config" || p == "/api/ibkr/flex-config/migrate") {
		r = r.WithContext(context.WithValue(r.Context(), schedulerKey{}, a.schedule))
	}
	ctx := context.WithValue(r.Context(), sessionUserKey{}, u.ID)
	r = r.WithContext(context.WithValue(ctx, workspaceIdentity{}, u))
	if !u.Admin {
		if a.members == nil || p == "/admin" || strings.HasPrefix(p, "/api/admin/") {
			writeError(w, 403, "无访问权限")
			return
		}
		a.serveMember(w, r, u)
		return
	}
	if get && p == "/admin" {
		page(adminHTML)
		return
	}
	if strings.HasPrefix(p, "/api/admin/") {
		a.manage(w, r)
		return
	}
	a.next.ServeHTTP(w, r)
}

func (a *authServer) manage(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/admin/usage/") {
		a.usage.query(w, r)
		return
	}
	p := r.URL.Path
	if r.Method == "GET" {
		var list []authpolicy.Entry
		var err error
		switch p {
		case "/api/admin/users":
			list, err = a.identities().Users()
		case "/api/admin/invites":
			list, err = a.identities().Invites()
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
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
		code, err := a.identities().Invite()
		if err != nil {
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
		err = a.identities().Revoke(in.ID)
	case p == "/api/admin/users" && in.Enabled != nil:
		if a.schedule != nil {
			gate := a.schedule.gate(in.ID)
			gate.Lock()
			defer gate.Unlock()
			err = a.identities().SetEnabled(in.ID, *in.Enabled)
			if err == nil && !*in.Enabled {
				gate.stop()
			}
		} else {
			err = a.identities().SetEnabled(in.ID, *in.Enabled)
		}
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
type sessionUserKey struct{}
