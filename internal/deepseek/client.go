// Package deepseek implements the chat protocol. Authorization and tool
// execution belong to the caller.
package deepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const ChatURL = "https://api.deepseek.com/chat/completions"

func NewClient() *http.Client {
	return &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Adapter resolves credentials only when the authorized model path is called.
type Adapter struct {
	client *http.Client
	config func() (string, string)
}

// One adapter per request keeps the model and key stable across tool rounds.
func NewAdapter(client *http.Client) *Adapter {
	return &Adapter{client: client, config: sync.OnceValues(loadConfig)}
}

func loadConfig() (string, string) {
	key := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY"))
	if key == "" {
		b, _ := os.ReadFile("data/deepseek.key")
		key = strings.TrimSpace(string(b))
	}
	model := strings.TrimSpace(os.Getenv("DEEPSEEK_MODEL"))
	if model == "" {
		model = "deepseek-flash"
	}
	return key, model
}

func (a *Adapter) Round(ctx context.Context, messages []Message, tools []any) (Message, error) {
	key, model := a.config()
	if key == "" {
		return Message{}, errors.New("未配置 DeepSeek，可继续使用本地快捷操作和记忆")
	}
	resp, err := a.send(ctx, key, model, messages, tools)
	if err != nil {
		return Message{}, errors.New("DeepSeek 连接失败，可重试或使用快捷操作")
	}
	defer resp.Body.Close()
	msg, err := ReadRound(resp.Body, func(string) error { return nil })
	if err != nil {
		return Message{}, errors.New("模型回复不完整，请重试")
	}
	return msg, nil
}

func (a *Adapter) send(ctx context.Context, key, model string, messages []Message, tools []any) (*http.Response, error) {
	body := map[string]any{
		"model": model, "max_tokens": 2400, "thinking": map[string]string{"type": "disabled"},
		"messages": messages, "stream": true,
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, ChatURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	response, err := a.client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("unexpected HTTP status %d", response.StatusCode)
	}
	return response, nil
}
