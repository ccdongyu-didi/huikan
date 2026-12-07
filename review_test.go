package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type reviewTransport func(*http.Request) (*http.Response, error)

func (transport reviewTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func deepSeekTestEvents(chunks ...string) string {
	return "data: " + strings.Join(chunks, "\n\ndata: ") + "\n\ndata: [DONE]\n\n"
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
			Model    string          `json:"model"`
			Messages []reviewMessage `json:"messages"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if request.Header.Get("Authorization") != "Bearer test-key" || payload.Model != "deepseek-flash" ||
			len(payload.Messages) != 4 || payload.Messages[2].Role != "assistant" || payload.Messages[2].Content != "首轮复盘" || payload.Messages[3].Content != "哪些交易贡献最多？" || !strings.Contains(payload.Messages[1].Content, `"netPnLUSD":397`) ||
			strings.Contains(payload.Messages[1].Content, "local-only") {
			t.Fatalf("unexpected DeepSeek request: %+v", payload)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
			deepSeekTestEvents(`{"choices":[{"finish_reason":"stop","delta":{"content":"复盘报告"}}]}`),
		))}, nil
	})}
	closings, _ := reviewClosings(data)
	report, _, err := runReviewAgent(ctx, client, deepSeekChatURL, "test-key", "deepseek-flash", reviewRequest{
		reviewRange: data.reviewRange, History: []reviewMessage{{Role: "assistant", Content: "首轮复盘"}}, Question: "哪些交易贡献最多？",
	}, closings, func(reviewStreamEvent) error { return nil })
	if err != nil || report.Content != "复盘报告" {
		t.Fatalf("unexpected DeepSeek response: %q, %v", report.Content, err)
	}
}

func TestReadDeepSeekStream(t *testing.T) {
	const chunks = "data: {\"choices\":[{\"delta\":{\"content\":\"**复盘\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"结果**\"},\"finish_reason\":\"stop\"}]}\n\n"
	var received []string
	collect := func(text string) error {
		received = append(received, text)
		return nil
	}
	if _, err := readDeepSeekRound(strings.NewReader(chunks+"data: [DONE]\n\n"), collect); err != nil {
		t.Fatal(err)
	}
	if len(received) != 2 || strings.Join(received, "") != "**复盘结果**" {
		t.Fatalf("received chunks: %q", received)
	}
	if _, err := readDeepSeekRound(strings.NewReader(chunks), collect); err == nil {
		t.Fatal("stream ending without completion was accepted")
	}
}

func TestReviewAgentUsesToolResultsBeforeStreamingAnswer(t *testing.T) {
	data := reviewData{Trades: []reviewTrade{
		{ID: "lot-private-a", CloseID: "close-private", Asset: "SPY", Side: "short", OptionType: "call", Date: "2026-11-03", OpenDate: "2026-10-29", Expiration: "2026-11-20", Entry: 3, Exit: 1, Strike: 600, Quantity: 2, NetPnL: 100},
		{ID: "lot-private-b", CloseID: "close-private", Asset: "SPY", Side: "short", OptionType: "call", Date: "2026-11-03", OpenDate: "2026-11-01", Expiration: "2026-11-20", Entry: 3, Exit: 1, Strike: 600, Quantity: 1, NetPnL: -130},
		{ID: "manual-private", Asset: "SPY", Side: "long", OptionType: "put", Date: "2026-11-04", Quantity: 1, NetPnL: 70},
	}}
	closings, refs := reviewClosings(data)
	stats := summarizeClosings(closings)
	if stats.Count != 2 || stats.NetPnL != 40 || stats.WinRate != 50 || refs[closings[0].Ref] != "close:close-private" {
		t.Fatalf("incorrect closing stats: %+v", stats)
	}
	calls := 0
	client := &http.Client{Transport: reviewTransport(func(request *http.Request) (*http.Response, error) {
		var payload struct {
			ToolChoice string `json:"tool_choice"`
			Messages   []reviewMessage
			Tools      []json.RawMessage
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(payload.Messages[1].Content, "PRIVATE_PREFERENCE") || strings.Contains(payload.Messages[1].Content, `"preferences":`) {
			t.Fatal("disabled preferences reached the planner")
		}
		calls++
		var output string
		switch calls {
		case 1:
			if payload.ToolChoice != "auto" || len(payload.Tools) != 3 ||
				!strings.Contains(payload.Messages[1].Content, `"2026-12":{"count":0`) ||
				!strings.Contains(payload.Messages[1].Content, `"long/put":{"count":1`) {
				t.Fatalf("incorrect tool options or baseline: %+v", payload)
			}
			output = deepSeekTestEvents(
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"search_trades","arguments":"{\"asset\":\"SPY\""}}]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":",\"side\":\"short\",\"optionType\":\"call\",\"to\":\"2026-11-30\"}"}}]},"finish_reason":"tool_calls"}]}`,
			)
		case 2:
			last := payload.Messages[len(payload.Messages)-1]
			if payload.ToolChoice != "auto" || last.Role != "tool" || last.ToolCallID != "call_1" ||
				!strings.Contains(last.Content, `"avgHoldingDays":4`) || !strings.Contains(last.Content, `"avgOpenDTE":21`) ||
				!strings.Contains(last.Content, closings[0].Ref) {
				t.Fatalf("planner missing evidence: %+v", last)
			}
			output = deepSeekTestEvents(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_2","type":"function","function":{"name":"get_trade","arguments":"{\"ref\":\"` +
				closings[0].Ref + `\"}"}}]},"finish_reason":"tool_calls"}]}`)
		case 3:
			last := payload.Messages[len(payload.Messages)-1]
			if last.Role != "tool" || !strings.Contains(last.Content, `"holdingDays":5`) ||
				!strings.Contains(last.Content, `"strike":600`) {
				t.Fatalf("planner missing trade breakdown: %+v", last)
			}
			output = deepSeekTestEvents(`{"choices":[{"delta":{"content":"已获得足够证据"},"finish_reason":"stop"}]}`)
		default:
			t.Fatal("unexpected planning call")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(output))}, nil
	})}
	result, queries, err := runReviewAgent(context.Background(), client, deepSeekChatURL, "fake", "deepseek-flash",
		reviewRequest{reviewRange: reviewRange{"2026-11-01", "2026-12-31"}, Question: "SPY Short Call 表现如何？", SkipPreferences: true,
			preferences: reviewPreferences{WatchSymbols: []string{"PRIVATE_PREFERENCE"}, Rules: []reviewRule{{Kind: "style", Enabled: true, Text: "PRIVATE_PREFERENCE"}}}}, closings, func(reviewStreamEvent) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(queries) != 2 || queries[1].Tool != "get_trade" || queries[0].Filter.Side != "short" || queries[0].Filter.From != "2026-11-01" ||
		queries[0].Filter.To != "2026-11-30" || queries[0].Count != 1 {
		t.Fatalf("incorrect executed query: %+v", queries)
	}
	if result.Role != "assistant" || result.Content != "已获得足够证据" || len(result.ToolCalls) != 0 {
		t.Fatalf("incorrect final message: %+v", result)
	}
}

func TestReviewAggregatesCrossGroupsAndPaginatesWithoutLosingTotals(t *testing.T) {
	lots := make([]reviewTrade, 0, 14)
	for i := 0; i < 13; i++ {
		lots = append(lots, reviewTrade{ID: fmt.Sprint(i), Asset: "SPY", Side: "short", OptionType: "call",
			Date: "2026-11-03", OpenDate: "2026-11-01", Expiration: "2026-11-20", Quantity: 1})
	}
	lots = append(lots, reviewTrade{ID: "unknown-open", Asset: "SPY", Side: "short", OptionType: "put", Date: "2026-11-03", Quantity: 1})
	closings, _ := reviewClosings(reviewData{Trades: lots})
	group, err := runReviewTool("group_trades", reviewFilter{GroupBy: "assetSideOptionType"}, closings)
	if err != nil {
		t.Fatal(err)
	}
	groups := group.(map[string]any)["groups"].(map[string]reviewStats)
	call, put := groups["SPY/short/call"], groups["SPY/short/put"]
	if call.Count != 13 || call.HoldingSamples != 13 || call.AvgHoldingDays == nil || *call.AvgHoldingDays != 2 ||
		put.Count != 1 || put.HoldingSamples != 0 || put.AvgOpenDTE != nil {
		t.Fatalf("unexpected cross groups: %+v", groups)
	}
	first, err := runReviewTool("search_trades", reviewFilter{OptionType: "call"}, closings)
	if err != nil {
		t.Fatal(err)
	}
	page := first.(map[string]any)
	second, err := runReviewTool("search_trades", reviewFilter{OptionType: "call", Offset: page["nextOffset"].(int)}, closings)
	if err != nil {
		t.Fatal(err)
	}
	last := second.(map[string]any)
	if last["stats"].(reviewStats).Count != 13 || len(page["trades"].([]reviewClosing)) != 12 ||
		len(last["trades"].([]reviewClosing)) != 1 || last["nextOffset"] != nil {
		t.Fatalf("unexpected detail pagination: %+v %+v", page, last)
	}
}

func TestReviewGroupsShortCallDurationByExpiration(t *testing.T) {
	closings, _ := reviewClosings(reviewData{Trades: []reviewTrade{
		{ID: "a", Side: "short", OptionType: "call", Date: "2026-11-03", OpenDate: "2026-11-01", Expiration: "2026-11-20", Quantity: 1},
		{ID: "b", Side: "short", OptionType: "call", Date: "2026-11-03", Expiration: "2026-11-20", Quantity: 1},
		{ID: "c", Side: "short", OptionType: "call", Date: "2026-11-03", OpenDate: "2026-11-03", Expiration: "2026-12-18", Quantity: 1},
		{ID: "d", Side: "short", OptionType: "put", Date: "2026-11-03", OpenDate: "2026-11-01", Expiration: "2026-11-27", Quantity: 1},
		{ID: "e", Side: "long", OptionType: "call", Date: "2026-11-03", OpenDate: "2026-11-01", Expiration: "2026-11-27", Quantity: 1},
	}})
	result, err := runReviewTool("group_trades", reviewFilter{
		From: "2026-11-01", To: "2026-11-30", Side: "short", OptionType: "call", GroupBy: "expiration",
	}, closings)
	if err != nil {
		t.Fatal(err)
	}
	groups := result.(map[string]any)["groups"].(map[string]reviewStats)
	nov, dec := groups["2026-11-20"], groups["2026-12-18"]
	if len(groups) != 2 || nov.Count != 2 || nov.HoldingSamples != 1 || nov.OpenDTESamples != 1 ||
		nov.AvgHoldingDays == nil || *nov.AvgHoldingDays != 2 || nov.AvgOpenDTE == nil || *nov.AvgOpenDTE != 19 ||
		dec.Count != 1 || dec.AvgHoldingDays == nil || *dec.AvgHoldingDays != 0 ||
		dec.AvgOpenDTE == nil || *dec.AvgOpenDTE != 45 {
		t.Fatalf("incorrect expiration groups: %+v", groups)
	}
}

func TestReviewStreamDebugCapturesBothModelCalls(t *testing.T) {
	const key = "debug-test-credential"
	previous := deepSeekClient
	t.Cleanup(func() { deepSeekClient = previous })
	plan := deepSeekTestEvents(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"search_trades","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	answer := `data: {"choices":[{"delta":{"content":"复盘结果"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
	for _, debug := range []bool{false, true} {
		calls := 0
		fail := false
		deepSeekClient = &http.Client{Transport: reviewTransport(func(request *http.Request) (*http.Response, error) {
			calls++
			if request.Header.Get("Authorization") != "Bearer "+key {
				t.Fatal("missing upstream authorization")
			}
			body := plan
			if calls == 2 {
				body = answer
			}
			status := http.StatusOK
			if fail {
				status = http.StatusUnauthorized
				body = `{"error":"rejected debug-test-credential"}`
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		input := reviewRequest{reviewRange: reviewRange{"2026-01-01", "2026-02-01"}, Debug: debug}
		recorder := httptest.NewRecorder()
		(&service{}).streamReview(recorder, context.Background(), key, "fake", nil, input, reviewResponse{})
		wire := recorder.Body.String()
		if strings.Contains(wire, key) || !strings.Contains(wire, "复盘结果") {
			t.Fatalf("unexpected reply: %s", wire)
		}
		var traces []reviewLLMTrace
		decoder := json.NewDecoder(strings.NewReader(wire))
		for decoder.More() {
			var event reviewStreamEvent
			if err := decoder.Decode(&event); err != nil {
				t.Fatal(err)
			}
			if event.Trace != nil {
				traces = append(traces, *event.Trace)
			}
		}
		if !debug && len(traces) != 0 {
			t.Fatal("debug trace was sent with debugging disabled")
		}
		if debug && (len(traces) != 2 || traces[0].Stage != "round" || traces[0].Output != plan ||
			!strings.Contains(traces[0].Input, "tool_choice") || traces[1].Stage != "round" ||
			!strings.Contains(traces[1].Input, `"tool_call_id":"call_1"`) || traces[1].Output != answer) {
			t.Fatalf("unexpected traces: %+v", traces)
		}
		if debug {
			fail = true
			recorder := httptest.NewRecorder()
			(&service{}).streamReview(recorder, context.Background(), key, "fake", nil, input, reviewResponse{})
			wire := recorder.Body.String()
			if strings.Contains(wire, key) || !strings.Contains(wire, `"status":401`) || !strings.Contains(wire, `"type":"error"`) {
				t.Fatalf("unexpected debug failure: %s", wire)
			}
		}
	}
}

func TestReviewAgentStopsToolsAtBudget(t *testing.T) {
	modelCalls, toolRounds := 0, 0
	client := &http.Client{Transport: reviewTransport(func(request *http.Request) (*http.Response, error) {
		modelCalls++
		var body struct {
			ToolChoice string          `json:"tool_choice"`
			Messages   []reviewMessage `json:"messages"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		var output string
		if modelCalls <= reviewMaxToolRounds {
			if body.ToolChoice != "auto" {
				t.Fatalf("tools unavailable too early: %s", body.ToolChoice)
			}
			output = deepSeekTestEvents(fmt.Sprintf(
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_%d","type":"function","function":{"name":"search_trades","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, modelCalls))
		} else {
			if body.ToolChoice != "none" || !strings.Contains(body.Messages[0].Content, "工具查询次数已用完") {
				t.Fatal("final round did not disable additional tool calls")
			}
			output = deepSeekTestEvents(`{"choices":[{"delta":{"content":"按已有结果回答"},"finish_reason":"stop"}]}`)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(output))}, nil
	})}
	report, queries, err := runReviewAgent(context.Background(), client, deepSeekChatURL, "fake", "deepseek-flash",
		reviewRequest{reviewRange: reviewRange{"2026-11-01", "2026-12-31"}}, nil, func(event reviewStreamEvent) error {
			if event.Type == "tools" {
				toolRounds++
			}
			return nil
		})
	if err != nil || report.Content != "按已有结果回答" || toolRounds != reviewMaxToolRounds ||
		modelCalls != reviewMaxToolRounds+1 || len(queries) != reviewMaxToolRounds {
		t.Fatalf("unexpected loop outcome: calls %d, tool rounds %d, queries %d, report %+v, error %v",
			modelCalls, toolRounds, len(queries), report, err)
	}
}

func TestReadDeepSeekStreamRejectsSplitToolMarkup(t *testing.T) {
	var output strings.Builder
	var stream strings.Builder
	for _, text := range []string{"区间表现\n", "<｜", "｜DS", "ML｜｜ calls>", "工具参数"} {
		chunk, err := json.Marshal(map[string]any{"choices": []any{
			map[string]any{"delta": map[string]string{"content": text}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		stream.WriteString("data: " + string(chunk) + "\n\n")
	}
	_, err := readDeepSeekRound(strings.NewReader(stream.String()), func(text string) error {
		output.WriteString(text)
		return nil
	})
	if !errors.Is(err, errDeepSeekToolMarkup) || output.String() != "区间表现\n" {
		t.Fatalf("unexpected stream output %q, error %v", output.String(), err)
	}
}
