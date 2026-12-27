package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"huikan/internal/agent"
	"huikan/internal/deepseek"
)

var deepSeekClient = deepseek.NewClient()

func (s *service) assistant(owner int64) *agent.Service {
	options := agent.Options{LocalOnly: s.member || s.demo, PMCC: pmccEnabled(), Import: strings.Contains(string(indexHTML), `data-view="import"`)}
	if !options.LocalOnly {
		options.Model = deepseek.NewAdapter(deepSeekClient)
	}
	if tradeReviewAvailable() {
		options.Review = runTradeReview
	}
	return agent.New(s.db, owner, options)
}

func (s *service) agentAPI(w http.ResponseWriter, r *http.Request) {
	owner, _ := r.Context().Value(sessionUserKey{}).(int64)
	if owner <= 0 {
		writeError(w, 403, "请先登录")
		return
	}
	if r.Method != "POST" {
		methodNotAllowed(w, "POST")
		return
	}
	var in agent.Input
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in) != nil {
		writeError(w, 400, "请求无效")
		return
	}
	ctx := r.Context()
	app := s.assistant(owner)
	if in.Op != "ask" && in.Thread != 0 && !app.OwnsThread(ctx, in.Thread) {
		writeError(w, 404, "未找到会话")
		return
	}
	in.Question = strings.TrimSpace(in.Question)
	in.Body = strings.TrimSpace(in.Body)
	var result any
	var err error
	switch in.Op {
	case "state":
		result, err = app.State(ctx, in.Thread)
	case "save", "delete":
		err = app.ChangeMemory(ctx, in)
		switch err {
		case agent.ErrMemoryID, agent.ErrMemory:
			writeError(w, 400, err.Error())
			return
		case agent.ErrMissingMemory:
			writeError(w, 404, err.Error())
			return
		}
	case "card":
		result, err = app.OpenCard(ctx, in)
		if err != nil {
			writeError(w, 422, err.Error())
			return
		}
	case "append":
		var saved agent.SavedTurn
		saved, err = app.Append(ctx, in)
		if err == agent.ErrCards || err == agent.ErrMessage {
			writeError(w, 400, err.Error())
			return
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
		result, err = app.Ask(timed, in)
		if err == agent.ErrThread {
			writeError(w, 404, err.Error())
			return
		}
		if err == agent.ErrScope {
			writeError(w, 500, err.Error())
			return
		}
		if err != nil {
			writeError(w, 422, err.Error())
			return
		}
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
