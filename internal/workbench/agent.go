package workbench

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"huikan/internal/agent"
	"huikan/internal/deepseek"
)

var deepSeekClient = deepseek.NewClient()

func (s *service) assistant(owner int64) *agent.Service {
	admin := !s.member && !s.demo
	options := agent.Options{
		Transactions:   s.analysisTrades,
		Model:          deepseek.NewAdapter(deepSeekClient),
		PMCC:           admin && pmccEnabled(),
		Import:         admin && strings.Contains(string(indexHTML), `data-view="import"`),
		PersonalImport: s.member && !s.demo,
		Simulated:      s.demo,
	}
	if tradeReviewAvailable() {
		options.Review = runTradeReview
	}
	return agent.New(s.db, owner, options)
}

func (s *service) agentAPI(w http.ResponseWriter, r *http.Request) {
	owner, _ := r.Context().Value(sessionUserKey{}).(int64)
	if owner <= 0 || guestRequest(r) {
		writeError(w, 403, "请先登录")
		return
	}
	if r.Method != "POST" {
		methodNotAllowed(w, "POST")
		return
	}
	in, ok := readAgentInput(w, r, 256<<10)
	if !ok {
		return
	}
	if s.member {
		// Only a current page may authorize an external request. A missing
		// scope must never let a stale demo tab send personal data.
		u, ok := r.Context().Value(workspaceIdentity{}).(identity)
		if in.Op == "ask" && in.Consent && (!ok || u.ID != owner || u.Guest || u.Admin || u.Demo != s.demo || len(r.Header.Values("X-Workspace")) != 1 || r.Header.Get("X-Workspace") != u.Scope()) {
			w.Header().Set("X-Workspace-Changed", "1")
			writeError(w, 409, "工作台已切换，请刷新")
			return
		}
		if !checkSharedAgentInput(w, &in, s.demo) {
			return
		}
	}
	s.serveAgent(w, r, s.assistant(owner), in, nil)
}

func readAgentInput(w http.ResponseWriter, r *http.Request, limit int64) (agent.Input, bool) {
	var in agent.Input
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF {
		writeError(w, 400, "请求无效")
		return in, false
	}
	in.Question = strings.TrimSpace(in.Question)
	in.Body = strings.TrimSpace(in.Body)
	return in, true
}

func checkSharedAgentInput(w http.ResponseWriter, in *agent.Input, simulated bool) bool {
	if simulated && ((in.Account != "" && in.Account != "DEMO") || (in.Currency != "" && in.Currency != "USD") || (in.Scope != nil && in.Scope.Account != "" && in.Scope.Account != "DEMO")) {
		writeError(w, 403, "当前空间仅支持模拟账户 DEMO 和 USD")
		return false
	}
	if in.Op == "ask" && len(in.Page) > 0 {
		// The UI sends view metadata and filters only. Never relay unsolicited
		// context such as an account identifier, credential or raw record.
		var page struct {
			View, Title, From, To, Asset, Side, Result, Search    string
			Closed, AccountFiltered, Selected, TagFiltered, Batch bool
		}
		if len(in.Page) > 4096 || json.Unmarshal(in.Page, &page) != nil {
			writeError(w, 400, "页面范围无效")
			return false
		}
		in.Page, _ = json.Marshal(page)
	}
	return true
}

func (s *service) serveAgent(w http.ResponseWriter, r *http.Request, app *agent.Service, in agent.Input, guest *guestAgentPage) {
	ctx := r.Context()
	if in.Op != "ask" && in.Thread != 0 && !app.OwnsThread(ctx, in.Thread) {
		writeError(w, 404, "未找到会话")
		return
	}
	var result any
	var err error
	switch in.Op {
	case "state":
		result, err = app.State(ctx, in.Thread)
	case "save", "delete":
		err = app.ChangeMemory(ctx, in)
		switch err {
		case agent.ErrMemoryID, agent.ErrMemory, agent.ErrGuestMemories:
			writeError(w, 400, err.Error())
			return
		case agent.ErrMissingMemory:
			writeError(w, 404, err.Error())
			return
		}
	case "card":
		var out agent.Reply
		out, err = app.OpenCard(ctx, in)
		if err == nil && guest == nil {
			issueReceipt(ctx, in, &out)
		}
		result = out
		if err != nil {
			writeError(w, 422, err.Error())
			return
		}
	case "append":
		if guest != nil && !guest.bindEvidence(&in) {
			writeError(w, 422, "交易结果已变化，请重新查询")
			return
		}
		if guest == nil && s.checkAppend(ctx, &in) != nil {
			writeError(w, 422, "交易结果已变化，请重新查询")
			return
		}
		var saved agent.SavedTurn
		saved, err = app.Append(ctx, in)
		if err == agent.ErrCards || err == agent.ErrMessage {
			writeError(w, 400, err.Error())
			return
		}
		if err == nil && guest != nil {
			guest.pending = nil
		}
		result = saved.Thread
		if len(in.Charts) > 0 {
			result = saved
		}
	case "ask":
		if in.Question == "" || len(in.Question) > 8000 {
			writeError(w, 400, "请确认模型使用范围并填写问题")
			return
		}
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(105 * time.Second))
		timed, cancel := context.WithTimeout(ctx, 100*time.Second)
		defer cancel()
		// Only the saved thread may supply follow-up evidence.
		in.Scope = nil
		if guest != nil {
			guest.pending = nil
		}
		reply, askErr := app.Ask(timed, in)
		if askErr != nil {
			status := http.StatusUnprocessableEntity
			switch askErr {
			case agent.ErrModelBusy:
				status = http.StatusTooManyRequests
			case agent.ErrThread:
				status = http.StatusNotFound
			case agent.ErrScope:
				status = http.StatusInternalServerError
			}
			writeError(w, status, askErr.Error())
			return
		}
		if guest != nil {
			guest.pending = &agent.Input{Thread: in.Thread, Question: in.Question, Scope: reply.Scope, Charts: reply.Charts}
		}
		if guest == nil {
			issueReceipt(ctx, in, &reply)
		}
		result = reply
	default:
		writeError(w, 400, "不支持此操作")
		return
	}
	if err != nil {
		writeError(w, 500, "本地存储失败，请重试")
		return
	}
	writeJSON(w, 200, result)
}
