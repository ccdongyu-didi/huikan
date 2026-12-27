package deepseek

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"huikan/internal/model"
)

const maxCallsPerRound = 6

type Message = model.Message
type ToolCall = model.ToolCall

var deepSeekToolMarkers = []string{"<｜｜DSML｜｜", "</｜｜DSML｜｜", "<||DSML||", "</||DSML||"}

var ErrToolMarkup = errors.New("unexpected DeepSeek tool markup in answer")

func SplitText(text string) (string, string, error) {
	pending := 0
	for _, marker := range deepSeekToolMarkers {
		if strings.Contains(text, marker) {
			return "", "", ErrToolMarkup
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

func ReadRound(source io.Reader, emit func(string) error) (Message, error) {
	scanner := bufio.NewScanner(io.LimitReader(source, 2<<20))
	scanner.Buffer(make([]byte, 8192), 128<<10)
	message := Message{Role: "assistant"}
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
					return Message{}, errors.New("missing tool calls")
				}
				ids := make(map[string]bool)
				for _, call := range message.ToolCalls {
					if call.Type != "function" || call.ID == "" || call.Function.Name == "" || ids[call.ID] {
						return Message{}, errors.New("invalid review tool call")
					}
					ids[call.ID] = true
				}
				message.Content = text.String() + pending
				return message, nil
			case "stop":
				if len(message.ToolCalls) != 0 || strings.TrimSpace(text.String()+pending) == "" {
					return Message{}, errors.New("incomplete review answer")
				}
				if len(pending) > 2 {
					return Message{}, ErrToolMarkup
				}
				if err := emitText(pending); err != nil {
					return Message{}, err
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
						ToolCall
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(line), &chunk); err != nil {
			return Message{}, err
		}
		for _, choice := range chunk.Choices {
			// 同一批工具的参数可能交错到达，按索引合并每个调用的片段。
			for _, delta := range choice.Delta.ToolCalls {
				if delta.Index < 0 || delta.Index >= maxCallsPerRound {
					return Message{}, errors.New("tool call index exceeds query limit")
				}
				for len(message.ToolCalls) <= delta.Index {
					message.ToolCalls = append(message.ToolCalls, ToolCall{})
				}
				call := &message.ToolCalls[delta.Index]
				call.ID += delta.ID
				call.Type += delta.Type
				call.Function.Name += delta.Function.Name
				call.Function.Arguments += delta.Function.Arguments
				if len(call.ID)+len(call.Type)+len(call.Function.Name)+len(call.Function.Arguments) > 16<<10 {
					return Message{}, errors.New("tool call exceeds length limit")
				}
			}
			if choice.Delta.Content != "" {
				content, tail, err := SplitText(pending + choice.Delta.Content)
				if err != nil {
					return Message{}, err
				}
				pending = tail
				if err := emitText(content); err != nil {
					return Message{}, err
				}
			}
			if choice.FinishReason != "" {
				finishReason = choice.FinishReason
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return Message{}, err
	}
	return Message{}, errors.New("DeepSeek stream incomplete")
}
