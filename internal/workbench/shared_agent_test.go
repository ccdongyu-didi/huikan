package workbench

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"huikan/internal/agent"
)

// The same deterministic stream exercises the real HTTP adapter in both API
// and browser tests. No model, quote provider, or production account is used.
func mockSharedAgent(t *testing.T) func() []string {
	t.Helper()
	t.Setenv("DEEPSEEK_API_KEY", "shared-test-key")
	old := deepSeekClient
	t.Cleanup(func() { deepSeekClient = old })
	var mu sync.Mutex
	var requests []string
	deepSeekClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if r.Header.Get("Authorization") != "Bearer shared-test-key" {
			t.Error("wrong shared key")
		}
		var input struct {
			Messages []struct{ Role, Content string }
		}
		if err = json.Unmarshal(body, &input); err != nil || len(input.Messages) < 2 {
			return nil, fmt.Errorf("invalid test model input")
		}
		mu.Lock()
		requests = append(requests, string(body))
		mu.Unlock()
		last := input.Messages[len(input.Messages)-1]
		event := `{"choices":[{"delta":{"content":"模型分析已完成"},"finish_reason":"stop"}]}`
		if last.Role == "user" && strings.Contains(last.Content, "亏损前三笔") {
			event = `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"r1","type":"function","function":{"name":"search_trades","arguments":"{\"sort\":\"largest_loss\",\"limit\":3}"}}]},"finish_reason":"tool_calls"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(deepSeekTestEvents(event)))}, nil
	})}
	return func() []string { mu.Lock(); defer mu.Unlock(); return append([]string{}, requests...) }
}

type agentPageClient struct {
	server               *authServer
	cookie, scope, token string
	guest                bool
}

func (p agentPageClient) call(t *testing.T, in agent.Input, want int) []byte {
	t.Helper()
	addr := p.server.origin.String()
	path := "/api/agent"
	if p.guest {
		path = "/guest/api/agent"
	}
	if in.Today == "" {
		in.Today = latestCompletedSession()
	}
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, addr+path, bytes.NewReader(body))
	r.Header.Set("Origin", addr)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Workspace", p.scope)
	r.Header.Set("X-User", "dongyu")
	if p.cookie != "" {
		r.AddCookie(&http.Cookie{Name: p.server.cookieName(), Value: p.cookie})
	}
	if p.token != "" {
		r.Header.Set(guestAgentHeader, p.token)
	}
	w := httptest.NewRecorder()
	p.server.ServeHTTP(w, r)
	if w.Code != want || len(w.Result().Cookies()) != 0 || strings.Contains(w.Body.String(), "shared-test-key") {
		t.Fatalf("%s %s: got %d want %d: %.250s", path, in.Op, w.Code, want, w.Body.String())
	}
	return w.Body.Bytes()
}

func (p agentPageClient) start(t *testing.T) agentPageClient {
	t.Helper()
	var out struct{ Token string }
	if json.Unmarshal(p.call(t, agent.Input{Op: "start"}, 200), &out) != nil || len(out.Token) != 32 {
		t.Fatal("missing page token")
	}
	p.token = out.Token
	return p
}

func TestSharedAgentKeyFileReload(t *testing.T) {
	// Use only a temporary working directory so this also runs on hosts
	// with a real project key on disk. Provider traffic stays in the mock.
	dir := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(wd); err != nil {
			t.Fatal(err)
		}
	}()
	a := memberFixture(t, "https://test.invalid")
	calls := mockSharedAgent(t)
	t.Setenv("DEEPSEEK_API_KEY", "")
	session, err := a.identities().Register("one", "password1", "invite-one")
	if err != nil {
		t.Fatal(err)
	}
	member := agentPageClient{server: a, cookie: session, scope: "2-true"}
	guest := agentPageClient{server: a, scope: "guest", guest: true}.start(t)
	ask := agent.Input{Op: "ask", Question: "请解释复盘思路", Consent: true}
	for _, p := range []agentPageClient{member, guest} {
		if !bytes.Contains(p.call(t, ask, 422), []byte("未配置 DeepSeek")) {
			t.Fatal("expected missing-key guidance")
		}
		p.call(t, agent.Input{Op: "ask", Question: "亏损前三笔", Consent: true}, 200)
	}
	if len(calls()) != 0 {
		t.Fatal("local queries must work without a key")
	}
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("data/deepseek.key", []byte("shared-test-key\n"), 0400); err != nil {
		t.Fatal(err)
	}
	for _, p := range []agentPageClient{member, guest} {
		if !bytes.Contains(p.call(t, ask, 200), []byte("模型分析已完成")) {
			t.Fatal("file was not picked up by the next authorized request")
		}
	}
	if len(calls()) != 2 {
		t.Fatal("expected one call for each role")
	}
}

func TestSharedAgentAuthorization(t *testing.T) {
	t.Setenv("HUIKAN_PMCC", "1")
	a := memberFixture(t, "https://test.invalid")
	calls := mockSharedAgent(t)
	session, err := a.identities().Register("one", "password1", "invite-one")
	if err != nil {
		t.Fatal(err)
	}
	member := agentPageClient{server: a, cookie: session, scope: "2-true"}
	guest := agentPageClient{server: a, cookie: session, scope: "guest", guest: true}.start(t)
	query := agent.Input{Op: "ask", Question: "分析亏损前三笔的共同点", Page: json.RawMessage(`{"view":"overview","account":"never-send-page-id","token":"never-send-token"}`)}
	member.call(t, agent.Input{Op: "save", Kind: "偏好", Body: "member-demo-only"}, 200)
	guest.call(t, agent.Input{Op: "save", Kind: "偏好", Body: "guest-only"}, 200)
	for _, page := range []agentPageClient{member, guest} {
		before := len(calls())
		ask := query
		if !bytes.Contains(page.call(t, ask, 422), []byte("需要授权")) {
			t.Fatal("missing consent prompt")
		}
		ask.Consent = true
		ask.Account = "PRIVATE"
		page.call(t, ask, 403)
		ask.Account = "DEMO"
		ask.Thread = 500
		page.call(t, ask, 404)
		ask.Thread = 0
		for _, q := range []string{"亏损前三笔", "当前持仓", "风险概览", "你能做什么"} {
			local := agent.Input{Op: "ask", Question: q, Consent: true}
			body := page.call(t, local, 200)
			if bytes.Contains(body, []byte("PMCC")) || bytes.Contains(body, []byte("同步导入")) {
				t.Fatalf("admin guide in sample: %s", body)
			}
		}
		if len(calls()) != before {
			t.Fatal("local or unauthorized query went external")
		}
		var result agent.Reply
		if json.Unmarshal(page.call(t, ask, 200), &result) != nil || len(result.Charts) != 3 || !strings.Contains(result.Text, "模型分析已完成") || !strings.Contains(result.Trace, "DeepSeek") {
			t.Fatalf("model result: %+v", result)
		}
		inputs := calls()[before:]
		if len(inputs) != 2 {
			t.Fatal("missing model tool loop", len(inputs))
		}
		expected, foreign := "member-demo-only", "guest-only"
		if page.guest {
			expected, foreign = foreign, expected
		}
		for _, raw := range inputs {
			if !strings.Contains(raw, expected) || !strings.Contains(raw, "模拟数据") {
				t.Fatal("missing workspace context")
			}
			for _, forbidden := range []string{foreign, "never-send-page-id", "never-send-token", session, guest.token, "sample-", "PMCC", "shared-test-key"} {
				if strings.Contains(raw, forbidden) {
					t.Fatal("unauthorized field or raw identifier in model input")
				}
			}
		}
	}
	user, err := a.identities().Resolve(session)
	if err != nil || a.identities().Switch(user) != nil {
		t.Fatal("switch failed")
	}
	query.Consent = true
	before := len(calls())
	member.call(t, query, 409)
	member.scope = ""
	member.call(t, query, 409)
	member.scope = "2-false"
	member.call(t, agent.Input{Op: "save", Kind: "偏好", Body: "personal-only"}, 200)
	query.Question = "请解释复盘思路"
	if !bytes.Contains(member.call(t, query, 200), []byte("模型分析已完成")) {
		t.Fatal("no model in personal workspace")
	}
	inputs := calls()[before:]
	if len(inputs) != 1 || !strings.Contains(inputs[0], "personal-only") || strings.Contains(inputs[0], "member-demo-only") || strings.Contains(inputs[0], "guest-only") || strings.Contains(inputs[0], "PMCC") {
		t.Fatal("personal model context crossed a workspace")
	}
	if err := a.identities().SetEnabled(user.ID, false); err != nil {
		t.Fatal(err)
	}
	member.call(t, query, 401)
	if len(calls()) != before+1 {
		t.Fatal("revoked session called model")
	}
}

func TestGuestAgentIsolation(t *testing.T) {
	a := memberFixture(t, "https://test.invalid")
	calls := mockSharedAgent(t)
	base := agentPageClient{server: a, scope: "guest", guest: true}
	first, second := base.start(t), base.start(t)
	if first.token == second.token {
		t.Fatal("shared page token")
	}
	ask := agent.Input{Op: "ask", Question: "亏损前三笔", Consent: true}
	base.call(t, ask, 403)
	wrong := first
	wrong.token = "invented"
	wrong.call(t, ask, 410)
	wrong = first
	wrong.scope = "2-true"
	wrong.call(t, ask, 409)
	wrong = first
	wrong.guest = false
	wrong.call(t, ask, 401)
	var reply agent.Reply
	if json.Unmarshal(first.call(t, ask, 200), &reply) != nil || len(reply.Charts) != 3 {
		t.Fatal("missing local cards")
	}
	// Even matching IDs supplied by a client cannot replace server evidence.
	appendInput := agent.Input{Op: "append", Question: ask.Question, Answer: "first-page-only", Scope: &agent.Scope{Keys: []string{"forged"}}, Charts: []agent.ChartItem{{Key: "forged"}}}
	second.call(t, appendInput, 422)
	var saved agent.SavedTurn
	if json.Unmarshal(first.call(t, appendInput, 200), &saved) != nil || saved.Thread == 0 || saved.ID == 0 {
		t.Fatal("guest append")
	}
	state := agent.Input{Op: "state", Thread: saved.Thread}
	card := agent.Input{Op: "card", ID: saved.ID, Thread: saved.Thread, Position: 2, Target: "chart"}
	for _, other := range []agent.Input{state, card, {Op: "ask", Question: "打开第二笔", Thread: saved.Thread, Consent: true}} {
		second.call(t, other, 404)
	}
	if data := first.call(t, state, 200); bytes.Contains(data, []byte("forged")) || !bytes.Contains(data, []byte("first-page-only")) {
		t.Fatal("incorrect saved evidence")
	}
	for _, in := range []agent.Input{card, {Op: "ask", Question: "打开第二笔", Thread: saved.Thread}} {
		var opened agent.Reply
		if json.Unmarshal(first.call(t, in, 200), &opened) != nil || len(opened.Keys) != 1 || opened.Keys[0] != reply.Keys[1] {
			t.Fatal("wrong original card", opened)
		}
	}
	first.call(t, agent.Input{Op: "save", Kind: "经验", Body: "guest-memory"}, 200)
	var data agent.State
	if json.Unmarshal(first.call(t, state, 200), &data) != nil || len(data.Memories) != 1 {
		t.Fatal("missing memory")
	}
	id := data.Memories[0].ID
	second.call(t, agent.Input{Op: "delete", ID: id}, 404)
	first.call(t, agent.Input{Op: "save", ID: id, Kind: "偏好", Body: "修正记忆"}, 200)
	if !bytes.Contains(first.call(t, state, 200), []byte("修正记忆")) {
		t.Fatal("memory not edited")
	}
	first.call(t, agent.Input{Op: "delete", ID: id}, 200)
	if bytes.Contains(first.call(t, state, 200), []byte("修正记忆")) {
		t.Fatal("memory not removed")
	}
	second.call(t, agent.Input{Op: "append", Question: "second-page-only", Answer: "guest-two"}, 200)
	if bytes.Contains(second.call(t, state, 200), []byte("first-page-only")) {
		t.Fatal("same local thread ID leaked across pages")
	}
	if len(calls()) != 0 {
		t.Fatal("unexpected model call")
	}
	sample, err := a.members.OpenGuest()
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"agent_threads", "agent_turns", "agent_memories", "agent_scopes", "agent_turn_cards"} {
		var n int
		if err := sample.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Fatal("guest persisted data", table, n, err)
		}
	}
	first.call(t, agent.Input{Op: "end"}, 204)
	first.call(t, state, 410)
	second.call(t, state, 200)
	a.guestAgents.expire(time.Now().Add(guestAgentIdle))
	second.call(t, state, 410)
}

func TestGuestAgentAdmission(t *testing.T) {
	const origin = "https://test.invalid"
	a := memberFixture(t, origin)
	calls := mockSharedAgent(t)
	for _, test := range []struct {
		origin, scope, mime, body string
		want                      int
	}{
		{"https://wrong.invalid", "guest", "application/json", `{"op":"start"}`, 403},
		{origin, "", "application/json", `{"op":"start"}`, 403},
		{origin, "guest", "text/plain", `{"op":"start"}`, 400},
		{origin, "guest", "application/json", `{"op":"start"}{}`, 400},
		{origin, "guest", "application/json", `{"op":"start","body":"` + strings.Repeat("x", 65536) + `"}`, 400},
	} {
		req := httptest.NewRequest("POST", origin+"/guest/api/agent", strings.NewReader(test.body))
		req.Header.Set("Origin", test.origin)
		req.Header.Set("X-Workspace", test.scope)
		req.Header.Set("Content-Type", test.mime)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != test.want {
			t.Fatal("unexpected guest admission", w.Code)
		}
	}
	p := agentPageClient{server: a, scope: "guest", guest: true}.start(t)
	pool := &a.guestAgents
	page, status := pool.acquire(p.token, time.Now())
	if status != 0 {
		t.Fatal("page unavailable")
	}
	p.call(t, agent.Input{Op: "state"}, 429)
	pool.release(page)
	for i := 0; i < cap(pool.slots); i++ {
		pool.slots <- struct{}{}
	}
	q := agent.Input{Op: "ask", Question: "解释复盘思路", Consent: true}
	p.call(t, q, 429)
	p.call(t, agent.Input{Op: "ask", Question: "当前持仓", Consent: true}, 200)
	if len(calls()) != 0 {
		t.Fatal("model request while full")
	}
	<-pool.slots
	for i := 0; i < 10; i++ {
		p.call(t, q, 200)
	}
	if len(calls()) != 10 {
		t.Fatal("unexpected guest question cap")
	}
}

func TestGuestAgentCapacity(t *testing.T) {
	var pool guestAgentPool
	now := time.Now()
	first := pool.start(now)
	for i := 1; i < maxGuestPages; i++ {
		pool.start(now.Add(time.Second))
	}
	if pool.start(now.Add(2*time.Second)) == "" || len(pool.pages) != maxGuestPages || pool.pages[first] != nil {
		t.Fatal("abandoned starts blocked a new page")
	}
	for id := range pool.pages {
		page, status := pool.acquire(id, now.Add(3*time.Second))
		if status != 0 {
			t.Fatal("missing page", status)
		}
		pool.release(page)
	}
	if pool.start(now.Add(4*time.Second)) != "" {
		t.Fatal("active conversation evicted")
	}
	if pool.start(now.Add(guestAgentIdle+time.Minute)) == "" || len(pool.pages) != 1 {
		t.Fatal("expired pages blocked a new page")
	}
}

func TestMySQLSharedAgent(t *testing.T) {
	store := disposableMySQL(t)
	auth, err := testIdentityDB(store)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	origin, err := url.Parse("https://test.invalid")
	if err != nil {
		t.Fatal(err)
	}
	a := &authServer{db: auth, origin: origin, members: newMemberStore(store.Workspace)}
	defer a.members.Close()
	invite, err := a.identities().Invite()
	if err != nil {
		t.Fatal(err)
	}
	key, err := a.identities().Register("viewer", "temporary-password1", invite)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := a.identities().Resolve(key)
	if err != nil {
		t.Fatal(err)
	}
	calls := mockSharedAgent(t)
	guest := agentPageClient{server: a, guest: true, scope: "guest", cookie: key}.start(t)
	member := agentPageClient{server: a, scope: viewer.Scope(), cookie: key}
	ask := agent.Input{Op: "ask", Question: "分析亏损前三笔的共同点", Consent: true}
	for _, page := range []agentPageClient{guest, member} {
		var reply agent.Reply
		if json.Unmarshal(page.call(t, ask, 200), &reply) != nil || len(reply.Charts) != 3 {
			t.Fatal("expected model result")
		}
		var saved agent.SavedTurn
		if json.Unmarshal(page.call(t, agent.Input{Op: "append", Question: ask.Question, Answer: reply.Text, Proof: reply.Proof, Scope: reply.Scope, Charts: reply.Charts}, 200), &saved) != nil {
			t.Fatal("save cards")
		}
		page.call(t, agent.Input{Op: "card", Position: 1, ID: saved.ID, Thread: saved.Thread, Target: "locate"}, 200)
	}
	a.members.Close()
	if !bytes.Contains(member.call(t, agent.Input{Op: "state"}, 200), []byte("亏损前三笔")) {
		t.Fatal("missing member history after reopen")
	}
	sample, err := a.members.OpenGuest()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := sample.db.QueryRow("SELECT COUNT(*) FROM agent_threads").Scan(&n); err != nil || n != 0 {
		t.Fatal("guest history persisted", n, err)
	}
	if len(calls()) != 4 {
		t.Fatal("unexpected number of calls", len(calls()))
	}
}
