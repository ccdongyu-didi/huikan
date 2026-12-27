package deepseek

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestReadDeepSeekStream(t *testing.T) {
	const chunks = "data: {\"choices\":[{\"delta\":{\"content\":\"**复盘\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"结果**\"},\"finish_reason\":\"stop\"}]}\n\n"
	var received []string
	collect := func(text string) error {
		received = append(received, text)
		return nil
	}
	if _, err := ReadRound(strings.NewReader(chunks+"data: [DONE]\n\n"), collect); err != nil {
		t.Fatal(err)
	}
	if len(received) != 2 || strings.Join(received, "") != "**复盘结果**" {
		t.Fatalf("received chunks: %q", received)
	}
	if _, err := ReadRound(strings.NewReader(chunks), collect); err == nil {
		t.Fatal("stream ending without completion was accepted")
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
	_, err := ReadRound(strings.NewReader(stream.String()), func(text string) error {
		output.WriteString(text)
		return nil
	})
	if !errors.Is(err, ErrToolMarkup) || output.String() != "区间表现\n" {
		t.Fatalf("unexpected stream output %q, error %v", output.String(), err)
	}
}
