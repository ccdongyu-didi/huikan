package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

type reviewTransport func(*http.Request) (*http.Response, error)

func (transport reviewTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestReviewDataAndDeepSeekRequest(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	item := trade{
		ID: "local-only-id", Asset: "AAPL", Market: "美股期权", OptionType: "put", Side: "short",
		Date: "2024-01-05", Expiration: "2024-01-19", Strike: 100, Entry: 3, Exit: 1,
		Quantity: 2, Multiplier: 100, Fees: 3, Note: "local-only-note",
	}
	if _, err := insertTrade(ctx, db, item); err != nil {
		t.Fatal(err)
	}
	item.ID, item.Date = "excluded", "2024-02-05"
	if _, err := insertTrade(ctx, db, item); err != nil {
		t.Fatal(err)
	}
	data, err := (&service{db: db}).loadReviewData(ctx, reviewRange{"2024-01-05", "2024-01-05"})
	if err != nil || len(data.Trades) != 1 || data.NetPnL != 397 || data.Wins != 1 {
		t.Fatalf("unexpected review data: %+v, %v", data, err)
	}
	client := &http.Client{Transport: reviewTransport(func(request *http.Request) (*http.Response, error) {
		var payload struct {
			Model    string                     `json:"model"`
			Messages []struct{ Content string } `json:"messages"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if request.Header.Get("Authorization") != "Bearer test-key" || payload.Model != "deepseek-flash" ||
			len(payload.Messages) != 2 || !strings.Contains(payload.Messages[1].Content, `"netPnLUSD":397`) ||
			strings.Contains(payload.Messages[1].Content, "local-only") {
			t.Fatalf("unexpected DeepSeek request: %+v", payload)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
			`{"choices":[{"finish_reason":"stop","message":{"content":"复盘报告"}}]}`,
		))}, nil
	})}
	report, err := requestDeepSeek(ctx, client, "https://api.deepseek.com/chat/completions", "test-key", "deepseek-flash", data)
	if err != nil || report != "复盘报告" {
		t.Fatalf("unexpected DeepSeek response: %q, %v", report, err)
	}
}
