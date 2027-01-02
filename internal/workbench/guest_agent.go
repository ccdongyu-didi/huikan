package workbench

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"mime"
	"net/http"
	"sync"
	"time"

	"huikan/internal/agent"
	"huikan/internal/deepseek"
)

// Page tokens are independent of login cookies and guest analytics. They travel
// only in JSON at creation and a request header afterwards, never in a URL.
const guestAgentHeader = "X-Guest-Agent"
const guestAgentIdle = 30 * time.Minute
const maxGuestPages = 256

type guestAgentPage struct {
	conversation agent.GuestConversation
	pending      *agent.Input
	lastUse      time.Time
	busy         bool
	used         bool
}

// Bind guest card clicks and follow-ups to the server's own result. The browser
// can append a local help/remember message, but cannot manufacture evidence.
func (p *guestAgentPage) bindEvidence(in *agent.Input) bool {
	if prev := p.pending; prev != nil && prev.Thread == in.Thread && prev.Question == in.Question {
		in.Charts, in.Scope = prev.Charts, prev.Scope
		return true
	}
	return len(in.Charts) == 0 && in.Scope == nil
}

type guestAgentPool struct {
	mu    sync.Mutex
	pages map[string]*guestAgentPage
	slots chan struct{}
}

func (p *guestAgentPool) expire(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, page := range p.pages {
		if !page.busy && now.Sub(page.lastUse) >= guestAgentIdle {
			delete(p.pages, key)
		}
	}
}

func (p *guestAgentPool) maintain(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			p.expire(now)
		}
	}
}

func (p *guestAgentPool) start(now time.Time) string {
	var key [24]byte
	if _, err := rand.Read(key[:]); err != nil {
		return ""
	}
	token := base64.RawURLEncoding.EncodeToString(key[:])
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pages == nil {
		p.pages = make(map[string]*guestAgentPage)
		p.slots = make(chan struct{}, 4)
	}
	if len(p.pages) >= maxGuestPages {
		// A tab can disappear between start and its first request. Reclaim
		// abandoned tokens first, without evicting an active conversation.
		var unused string
		for id, page := range p.pages {
			if page.busy {
				continue
			}
			if now.Sub(page.lastUse) >= guestAgentIdle {
				delete(p.pages, id)
			} else if !page.used && (unused == "" || page.lastUse.Before(p.pages[unused].lastUse)) {
				unused = id
			}
		}
		if len(p.pages) >= maxGuestPages {
			if unused == "" {
				return ""
			}
			delete(p.pages, unused)
		}
	}
	p.pages[token] = &guestAgentPage{lastUse: now}
	return token
}

// Serialize a single page's changes without holding the pool lock during SQL
// or model work. A stale token can never be used to create a replacement page.
func (p *guestAgentPool) acquire(token string, now time.Time) (*guestAgentPage, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	page := p.pages[token]
	if page == nil {
		return nil, http.StatusGone
	}
	if page.busy {
		return nil, http.StatusTooManyRequests
	}
	if now.Sub(page.lastUse) >= guestAgentIdle {
		delete(p.pages, token)
		return nil, http.StatusGone
	}
	page.used, page.busy = true, true
	return page, 0
}

func (p *guestAgentPool) release(page *guestAgentPage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	page.lastUse = time.Now()
	page.busy = false
}

func (a *authServer) guestAgentAPI(w http.ResponseWriter, r *http.Request) {
	if !guestRequest(r) || r.Method != http.MethodPost || len(r.Header.Values("X-Workspace")) != 1 || r.Header.Get("X-Workspace") != "guest" {
		writeError(w, 403, "请从游客页面打开 Agent")
		return
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" || r.URL.RawQuery != "" || len(r.Header.Values(guestAgentHeader)) > 1 {
		writeError(w, 400, "游客 Agent 请求无效")
		return
	}
	in, ok := readAgentInput(w, r, 64<<10)
	if !ok {
		return
	}
	token := r.Header.Get(guestAgentHeader)
	pool := &a.guestAgents
	if in.Op == "start" && token == "" {
		token = pool.start(time.Now())
		if token == "" {
			writeError(w, 503, "游客 Agent 暂时繁忙，请稍后再试")
			return
		}
		writeJSON(w, 200, map[string]string{"token": token})
		return
	}
	if token == "" {
		writeError(w, 403, "请从游客页面打开 Agent")
		return
	}
	if in.Op == "end" {
		pool.mu.Lock()
		delete(pool.pages, token)
		pool.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	page, status := pool.acquire(token, time.Now())
	if status == http.StatusGone {
		writeError(w, status, "本页游客对话已过期，请刷新页面重新开始")
		return
	}
	if status != 0 {
		writeError(w, status, "正在处理上一个请求，请稍后重试")
		return
	}
	defer pool.release(page)
	if !checkSharedAgentInput(w, &in, true) {
		return
	}
	if a.members == nil {
		writeError(w, 503, "模拟数据暂时不可用")
		return
	}
	s, err := a.members.OpenGuest()
	if err != nil {
		writeError(w, 503, "模拟数据暂时不可用")
		return
	}
	app := page.conversation.Assistant(s.db, deepseek.NewAdapter(deepSeekClient), pool.slots, s.analysisTrades)
	s.serveAgent(w, r, app, in, page)
}
