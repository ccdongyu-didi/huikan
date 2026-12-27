package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"huikan/internal/agent"
)

func TestAgentIntentAPI(t *testing.T) {
	s := rankingFixture(t)
	for _, q := range []string{"近半年亏损前两笔，不要画图", "解释近半年亏损前两笔", "分析第二笔的买卖点", "近半年亏损前两笔有什么共同点", "不要打开第二笔", "第二笔的买卖点有什么问题", "亏损前两笔，只看排名"} {
		body := fmt.Sprintf(`{"op":"ask","today":"2026-12-22","question":%q}`, q)
		req := httptest.NewRequest("POST", "/api/agent", strings.NewReader(body))
		w := httptest.NewRecorder()
		s.handleAPI(w, req.WithContext(context.WithValue(req.Context(), sessionUserKey{}, int64(1))))
		b := w.Body.Bytes()
		if strings.Contains(q, "不要画图") || strings.Contains(q, "只看排名") {
			var a agent.Reply
			if w.Code != 200 || json.Unmarshal(b, &a) != nil || len(a.Keys) != 2 || a.Action != "" {
				t.Errorf("%s %s", q, b)
			}
		} else if w.Code != 422 || !strings.Contains(string(b), "需要授权") {
			t.Errorf("%s %s", q, b)
		}
	}
}

func TestAgentIntentPlanning(t *testing.T) {
	s := rankingFixture(t)
	t.Setenv("DEEPSEEK_API_KEY", "test")
	old := deepSeekClient
	defer func() { deepSeekClient = old }()
	for _, mode := range []string{"analysis", "clarify", "invalid", "navigate"} {
		t.Run(mode, func(t *testing.T) {
			round := 0
			deepSeekClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				round++
				if round > 2 {
					t.Fatal(round)
				}
				name, args := "search_trades", `{"sort":"largest_loss"}`
				if mode == "navigate" {
					name, args = "workbench", `{"action":"overview"}`
				} else if round == 2 {
					name, args = "clarify", `{"question":"按哪种口径？"}`
					if mode == "invalid" {
						args = `{"question":"按哪种口径？","action":"chart"}`
					}
				}
				data := deepSeekTestEvents(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"t%d","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`, round, name, args))
				if mode == "analysis" && round == 2 {
					data = deepSeekTestEvents(`{"choices":[{"delta":{"content":"两笔均为负收益。"},"finish_reason":"stop"}]}`)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
			})}
			out, err := s.assistant(1).Ask(context.Background(), agent.Input{Question: "解释近半年亏损前两笔，不要画图", Today: "2026-12-22", Consent: true})
			if mode == "invalid" || mode == "navigate" {
				if err == nil {
					t.Fatal(out)
				}
				return
			}
			if err != nil || out.Action != "" || round != 2 {
				t.Fatal(out, err)
			}
			if mode == "analysis" && (len(out.Keys) != 2 || !strings.Contains(out.Text, "两笔均为负收益。")) {
				t.Fatal(out)
			}
			if mode == "clarify" && (len(out.Keys) != 0 || out.Scope != nil || out.Text != "按哪种口径？") {
				t.Fatal(out)
			}
		})
	}
}
