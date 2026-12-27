package deepseek

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAdapterRounds(t *testing.T) {
	calls := 0
	client := NewClient()
	client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		calls++
		var req struct {
			Model    string
			Stream   bool
			Messages []Message
			Tools    []any
		}
		if r.URL.String() != ChatURL || r.Header.Get("Authorization") != "Bearer fixture" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "test-model" || !req.Stream || len(req.Messages) != 1 || len(req.Tools) != 1 {
			t.Fatal("unexpected request")
		}
		payload := "data: " + `{"choices":[{"delta":{"content":"测试"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
		if calls == 2 {
			payload = "data: [DONE]\n\n"
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	adapter := NewAdapter(client)
	t.Setenv("DEEPSEEK_API_KEY", "fixture")
	t.Setenv("DEEPSEEK_MODEL", "test-model")
	round := func() (Message, error) {
		return adapter.Round(context.Background(), []Message{{Role: "user", Content: "问题"}}, []any{"test"})
	}
	if msg, err := round(); err != nil || msg.Content != "测试" {
		t.Fatal(msg, err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "other")
	t.Setenv("DEEPSEEK_MODEL", "other")
	if _, err := round(); err == nil || calls != 2 {
		t.Fatal("incomplete stream accepted")
	}
}
