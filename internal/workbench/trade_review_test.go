package workbench

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"huikan/internal/agent"
)

func TestTradeReviewOffline(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := service{db: db}
	seedAgent(t, &s)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir("../.."); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	if !tradeReviewAvailable() {
		t.Skip("optional QuantSkills environment not installed")
	}
	for _, tc := range []struct{ q, want string }{
		{"复盘今年的交易", "共 13 笔，盈利 13 笔，胜率 100.00%，净盈亏 +1287.00"},
		{"trade-review 去年 long call", "净盈亏 -601.00"},
		{"交易复盘 今年 short put", "没有匹配"},
	} {
		out, err := s.assistant(1).Ask(context.Background(), agent.Input{Today: "2026-12-21", Question: tc.q})
		if err != nil || !strings.Contains(out.Text, tc.want) {
			t.Fatalf("%s: %v %s", tc.q, err, out.Text)
		}
	}

	t.Setenv("DEEPSEEK_API_KEY", "test")
	old := deepSeekClient
	defer func() { deepSeekClient = old }()
	rounds := 0
	deepSeekClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rounds++
		body, _ := io.ReadAll(r.Body)
		payload := deepSeekTestEvents(`{"choices":[{"delta":{"content":"复盘完成"},"finish_reason":"stop"}]}`)
		if rounds == 1 {
			if !strings.Contains(string(body), "trade_review") {
				t.Fatal("missing tool")
			}
			payload = deepSeekTestEvents(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"trade_review","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		} else if !strings.Contains(string(body), "+1287.00") {
			t.Fatal("missing full summary")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}
	out, err := s.assistant(1).Ask(context.Background(), agent.Input{Today: "2026-12-21", Question: "分析今年的交易归因", Consent: true})
	if err != nil || rounds != 2 || !strings.Contains(out.Text, "复盘完成") {
		t.Fatal(err, rounds, out)
	}

	r := httptest.NewRequest("POST", "/api/agent", strings.NewReader(`{"op":"ask","today":"2026-12-21","question":"复盘近三个月的交易"}`))
	w := httptest.NewRecorder()
	s.handleAPI(w, r.WithContext(context.WithValue(r.Context(), sessionUserKey{}, int64(1))))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "+1287.00") || rounds != 2 {
		t.Fatal(w.Code, w.Body.String(), rounds)
	}
}
