package workbench

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const reviewTradeLimit = 500
const reviewHistoryLimit = 9
const reviewQuestionLimit = 2000

type reviewRange struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type reviewMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	ToolCalls  []reviewToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type reviewRequest struct {
	reviewRange
	Question        string `json:"question,omitempty"`
	SkipPreferences bool   `json:"skipPreferences,omitempty"`
	Debug           bool   `json:"debug,omitempty"`
	preferences     reviewPreferences
	History         []reviewMessage `json:"history,omitempty"`
}

type reviewResponse struct {
	Report          string                 `json:"report,omitempty"`
	Model           string                 `json:"model"`
	Count           int                    `json:"count"`
	NetPnL          float64                `json:"netPnLUSD"`
	Evidence        map[string]string      `json:"evidence,omitempty"`
	Queries         []reviewQuery          `json:"queries,omitempty"`
	PreferenceUsage *reviewPreferenceUsage `json:"preferenceUsage,omitempty"`
}

type reviewStreamEvent struct {
	Type    string          `json:"type"`
	Text    string          `json:"text,omitempty"`
	Summary *reviewResponse `json:"summary,omitempty"`
	Trace   *reviewLLMTrace `json:"trace,omitempty"`
}

const deepSeekChatURL = "https://api.deepseek.com/chat/completions"

type reviewTrade struct {
	ID          string  `json:"-"`
	CloseID     string  `json:"-"`
	OpenDate    string  `json:"openDate,omitempty"`
	HoldingDays *int    `json:"holdingDays,omitempty"`
	OpenDTE     *int    `json:"openDTE,omitempty"`
	Asset       string  `json:"asset"`
	OptionType  string  `json:"optionType"`
	Side        string  `json:"side"`
	Date        string  `json:"closeDate"`
	Expiration  string  `json:"expiration"`
	Strike      float64 `json:"strike"`
	Entry       float64 `json:"entry,omitempty"`
	Exit        float64 `json:"exit"`
	Quantity    float64 `json:"quantity"`
	Multiplier  float64 `json:"multiplier"`
	Fees        float64 `json:"feesUSD"`
	NetPnL      float64 `json:"netPnLUSD"`
	PnLSource   string  `json:"pnlSource,omitempty"`
}

type reviewData struct {
	reviewRange
	Trades []reviewTrade `json:"trades"`
	NetPnL float64       `json:"netPnLUSD"`
	Wins   int           `json:"wins"`
	Losses int           `json:"losses"`
}

var deepSeekClient = &http.Client{
	Timeout: 60 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func (s *service) reviewTrades(w http.ResponseWriter, r *http.Request) {
	// A custom header makes cross-origin form submissions ineligible.
	if r.Header.Get("X-Trade-Review") != "1" {
		writeError(w, http.StatusBadRequest, "请从交易复盘面板发起请求")
		return
	}
	var input reviewRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	decoder.DisallowUnknownFields()
	var extra any
	if decoder.Decode(&input) != nil || !errors.Is(decoder.Decode(&extra), io.EOF) {
		writeError(w, http.StatusBadRequest, "复盘请求格式无效")
		return
	}
	dates := input.reviewRange
	input.Question = strings.TrimSpace(input.Question)
	if err := validateReviewConversation(input); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := time.Parse(time.DateOnly, dates.From); err != nil {
		writeError(w, http.StatusBadRequest, "开始日期无效")
		return
	}
	if _, err := time.Parse(time.DateOnly, dates.To); err != nil || dates.From > dates.To {
		writeError(w, http.StatusBadRequest, "结束日期无效或早于开始日期")
		return
	}

	key := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY"))
	if key == "" {
		fileKey, err := os.ReadFile("data/deepseek.key")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusServiceUnavailable, "无法读取本地 DeepSeek 密钥文件")
			return
		}
		key = strings.TrimSpace(string(fileKey))
	}
	if key == "" {
		writeError(w, http.StatusServiceUnavailable, "请配置本地 DeepSeek 密钥，操作见 README")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	dbData, err := s.loadReviewData(ctx, dates)
	if err != nil {
		log.Printf("load trade review data: %v", err)
		writeError(w, http.StatusInternalServerError, "读取复盘交易失败")
		return
	}
	switch {
	case len(dbData.Trades) == 0:
		writeError(w, http.StatusUnprocessableEntity, "所选范围内没有可复盘的已平仓期权")
		return
	case len(dbData.Trades) > reviewTradeLimit:
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("单次最多复盘 %d 笔，请缩小日期范围", reviewTradeLimit))
		return
	}
	if !input.SkipPreferences {
		input.preferences, err = s.loadReviewPreferences(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取复盘偏好")
			return
		}
	}
	model := envOr("DEEPSEEK_MODEL", "deepseek-flash")
	// The analysis request can outlast the normal HTTP write deadline.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(105 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		writeError(w, http.StatusInternalServerError, "无法启动复盘请求")
		return
	}
	closings, evidence := reviewClosings(dbData)
	stats := summarizeClosings(closings)
	summary := reviewResponse{Model: model, Count: stats.Count, NetPnL: stats.NetPnL, Evidence: evidence}
	if r.Header.Get("Accept") == "application/x-ndjson" {
		s.streamReview(w, ctx, key, model, closings, input, summary)
		return
	}
	answer, queries, err := runReviewAgent(ctx, deepSeekClient, deepSeekChatURL, key, model, input, closings, func(reviewStreamEvent) error { return nil })
	if err != nil {
		status, message := reviewUpstreamError(err)
		writeError(w, status, message)
		return
	}
	summary = completeReview(summary, input, answer, queries)
	summary.Report = strings.TrimSpace(answer.Content)
	writeJSON(w, http.StatusOK, summary)
}

func reviewUpstreamError(err error) (int, string) {
	log.Printf("DeepSeek trade review: %v", err)
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, "DeepSeek 响应超时，请稍后重试"
	}
	return http.StatusBadGateway, "DeepSeek 复盘失败，请检查 API 密钥、余额和网络"
}

func (s *service) streamReview(w http.ResponseWriter, ctx context.Context, key, model string, closings []reviewClosing, input reviewRequest, summary reviewResponse) {
	encoder := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	started := false
	send := func(event reviewStreamEvent) error {
		if !started {
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			w.Header().Set("X-Accel-Buffering", "no")
			started = true
		}
		if err := encoder.Encode(event); err != nil {
			return err
		}
		return controller.Flush()
	}
	if input.Debug {
		ctx = context.WithValue(ctx, reviewTraceKey{}, func(trace reviewLLMTrace) {
			_ = send(reviewStreamEvent{Type: "trace", Trace: &trace})
		})
	}
	answer, queries, err := runReviewAgent(ctx, deepSeekClient, deepSeekChatURL, key, model, input, closings, send)
	if err != nil {
		if ctx.Err() == context.Canceled {
			return
		}
		status, message := reviewUpstreamError(err)
		if errors.Is(err, errDeepSeekToolMarkup) {
			message = "DeepSeek 返回了异常的工具调用格式，请重试"
		}
		// HTTP 响应一旦开始，后续错误通过同一条 NDJSON 流通知前端。
		if started {
			_ = send(reviewStreamEvent{Type: "error", Text: message})
		} else {
			writeError(w, status, message)
		}
		return
	}
	summary = completeReview(summary, input, answer, queries)
	_ = send(reviewStreamEvent{Type: "done", Summary: &summary})
}

func completeReview(summary reviewResponse, input reviewRequest, answer reviewMessage, queries []reviewQuery) reviewResponse {
	summary.Queries = queries
	summary.PreferenceUsage = input.preferenceUsage()
	cited := make(map[string]string)
	for _, match := range reviewCitation.FindAllStringSubmatch(answer.Content, -1) {
		if target := summary.Evidence[match[1]]; target != "" {
			cited[match[1]] = target
		}
	}
	summary.Evidence = cited
	return summary
}

var reviewCitation = regexp.MustCompile(`\[(T[a-f0-9]{16})\]`)

var deepSeekToolMarkers = []string{"<｜｜DSML｜｜", "</｜｜DSML｜｜", "<||DSML||", "</||DSML||"}

var errDeepSeekToolMarkup = errors.New("unexpected DeepSeek tool markup in answer")

func splitDeepSeekText(text string) (string, string, error) {
	pending := 0
	for _, marker := range deepSeekToolMarkers {
		if strings.Contains(text, marker) {
			return "", "", errDeepSeekToolMarkup
		}
		for length := min(len(marker)-1, len(text)); length > pending; length-- {
			if strings.HasSuffix(text, marker[:length]) {
				pending = length
				break
			}
		}
	}
	return text[:len(text)-pending], text[len(text)-pending:], nil
}

func readDeepSeekRound(source io.Reader, emit func(string) error) (reviewMessage, error) {
	scanner := bufio.NewScanner(io.LimitReader(source, 2<<20))
	scanner.Buffer(make([]byte, 8192), 128<<10)
	message := reviewMessage{Role: "assistant"}
	var text strings.Builder
	var finishReason, pending string
	emitText := func(content string) error {
		if text.Len()+len(content) > 32<<10 {
			return errors.New("review response exceeds length limit")
		}
		text.WriteString(content)
		if content != "" && len(message.ToolCalls) == 0 {
			return emit(content)
		}
		return nil
	}
	for scanner.Scan() {
		line, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		line = strings.TrimSpace(line)
		// 等模型流结束后校验结束原因和工具调用，避免执行截断的参数。
		if line == "[DONE]" {
			switch finishReason {
			case "tool_calls":
				if len(message.ToolCalls) == 0 {
					return reviewMessage{}, errors.New("missing tool calls")
				}
				ids := make(map[string]bool)
				for _, call := range message.ToolCalls {
					if call.Type != "function" || call.ID == "" || call.Function.Name == "" || ids[call.ID] {
						return reviewMessage{}, errors.New("invalid review tool call")
					}
					ids[call.ID] = true
				}
				message.Content = text.String() + pending
				return message, nil
			case "stop":
				if len(message.ToolCalls) != 0 || strings.TrimSpace(text.String()+pending) == "" {
					return reviewMessage{}, errors.New("incomplete review answer")
				}
				if len(pending) > 2 {
					return reviewMessage{}, errDeepSeekToolMarkup
				}
				if err := emitText(pending); err != nil {
					return reviewMessage{}, err
				}
				message.Content = text.String()
				return message, nil
			}
			break
		}
		var chunk struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index int `json:"index"`
						reviewToolCall
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(line), &chunk); err != nil {
			return reviewMessage{}, err
		}
		for _, choice := range chunk.Choices {
			// 同一批工具的参数可能交错到达，按索引合并每个调用的片段。
			for _, delta := range choice.Delta.ToolCalls {
				if delta.Index < 0 || delta.Index >= reviewMaxCallsPerRound {
					return reviewMessage{}, errors.New("tool call index exceeds query limit")
				}
				for len(message.ToolCalls) <= delta.Index {
					message.ToolCalls = append(message.ToolCalls, reviewToolCall{})
				}
				call := &message.ToolCalls[delta.Index]
				call.ID += delta.ID
				call.Type += delta.Type
				call.Function.Name += delta.Function.Name
				call.Function.Arguments += delta.Function.Arguments
				if len(call.ID)+len(call.Type)+len(call.Function.Name)+len(call.Function.Arguments) > 16<<10 {
					return reviewMessage{}, errors.New("tool call exceeds length limit")
				}
			}
			if choice.Delta.Content != "" {
				content, tail, err := splitDeepSeekText(pending + choice.Delta.Content)
				if err != nil {
					return reviewMessage{}, err
				}
				pending = tail
				if err := emitText(content); err != nil {
					return reviewMessage{}, err
				}
			}
			if choice.FinishReason != "" {
				finishReason = choice.FinishReason
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return reviewMessage{}, err
	}
	return reviewMessage{}, errors.New("DeepSeek stream incomplete")
}

func validateReviewConversation(input reviewRequest) error {
	if len([]rune(input.Question)) > reviewQuestionLimit {
		return errors.New("追问最多 2000 字")
	}
	if len(input.History) == 0 {
		return nil
	}
	if input.Question == "" || len(input.History) > reviewHistoryLimit || len(input.History)%2 == 0 {
		return errors.New("对话上下文无效，请重新开始复盘")
	}
	for i, message := range input.History {
		role := "assistant"
		if i%2 == 1 {
			role = "user"
		}
		if message.Role != role || len(message.ToolCalls) != 0 || message.ToolCallID != "" || strings.TrimSpace(message.Content) == "" || len(message.Content) > 32<<10 {
			return errors.New("对话消息无效，请重新开始复盘")
		}
	}
	return nil
}

func (s *service) loadReviewData(ctx context.Context, dates reviewRange) (reviewData, error) {
	data := reviewData{reviewRange: dates}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, ibkr_close_id, open_date, asset, option_type, side, trade_date, expiration, strike, CASE WHEN ibkr_realized IS NULL THEN entry ELSE 0 END, exit,
			quantity, multiplier, fees - fee_rebate, ibkr_realized
		FROM trades
		WHERE trade_date BETWEEN ? AND ? AND option_type IN ('call', 'put')
			AND strike > 0 AND expiration <> '' AND multiplier > 0
		ORDER BY trade_date, id LIMIT ?`, dates.From, dates.To, reviewTradeLimit+1)
	if err != nil {
		return data, err
	}
	defer rows.Close()
	for rows.Next() {
		var item reviewTrade
		var realized sql.NullFloat64
		if err := rows.Scan(&item.ID, &item.CloseID, &item.OpenDate, &item.Asset, &item.OptionType, &item.Side, &item.Date, &item.Expiration,
			&item.Strike, &item.Entry, &item.Exit, &item.Quantity, &item.Multiplier, &item.Fees, &realized); err != nil {
			return data, err
		}
		premium := item.Exit - item.Entry
		if item.Side == "short" {
			premium = -premium
		}
		item.NetPnL = premium*item.Quantity*item.Multiplier - item.Fees
		if realized.Valid {
			item.NetPnL = realized.Float64
			item.PnLSource = "IBKR 已实现盈亏，开仓明细缺失"
		}
		data.NetPnL += item.NetPnL
		switch {
		case item.NetPnL > 0:
			data.Wins++
		case item.NetPnL < 0:
			data.Losses++
		}
		data.Trades = append(data.Trades, item)
	}
	return data, rows.Err()
}

type reviewTraceKey struct{}

type reviewLLMTrace struct {
	Stage     string `json:"stage"`
	Input     string `json:"input"`
	Output    string `json:"output,omitempty"`
	Status    int    `json:"status,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

const reviewTraceOutputLimit = 512 << 10

type reviewTraceBody struct {
	io.ReadCloser
	received bytes.Buffer
	finish   func(string, bool)
}

func (body *reviewTraceBody) Read(p []byte) (int, error) {
	n, err := body.ReadCloser.Read(p)
	remaining := reviewTraceOutputLimit + 1 - body.received.Len()
	body.received.Write(p[:min(n, remaining)])
	return n, err
}

func (body *reviewTraceBody) Close() error {
	err := body.ReadCloser.Close()
	if body.finish != nil {
		received := body.received.Bytes()
		body.finish(string(received[:min(len(received), reviewTraceOutputLimit)]), len(received) > reviewTraceOutputLimit)
		body.finish = nil
	}
	return err
}

func sendDeepSeek(ctx context.Context, client *http.Client, endpoint, key, model string, messages []reviewMessage, tools []any, toolChoice string) (*http.Response, error) {
	body := map[string]any{
		"model": model, "max_tokens": 2400, "thinking": map[string]string{"type": "disabled"},
		"messages": messages, "stream": true,
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = toolChoice
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	emitTrace, _ := ctx.Value(reviewTraceKey{}).(func(reviewLLMTrace))
	var trace reviewLLMTrace
	if emitTrace != nil {
		trace = reviewLLMTrace{Stage: "round", Input: strings.ReplaceAll(string(payload), key, "[已隐藏]")}
		if toolChoice == "none" {
			trace.Stage = "answer"
		}
	}
	response, err := client.Do(request)
	if err != nil {
		if emitTrace != nil {
			emitTrace(trace)
		}
		return nil, err
	}
	if emitTrace != nil {
		trace.Status = response.StatusCode
		response.Body = &reviewTraceBody{ReadCloser: response.Body, finish: func(output string, truncated bool) {
			trace.Output = strings.ReplaceAll(output, key, "[已隐藏]")
			trace.Truncated = truncated
			emitTrace(trace)
		}}
	}
	if response.StatusCode != http.StatusOK {
		if emitTrace != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, reviewTraceOutputLimit+1))
		}
		response.Body.Close()
		return nil, fmt.Errorf("unexpected HTTP status %d", response.StatusCode)
	}
	return response, nil
}
