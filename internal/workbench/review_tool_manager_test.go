package workbench

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func TestReviewToolsNodePreservesResultsAndRecoverableErrors(t *testing.T) {
	ctx := context.Background()
	manager := reviewToolManager{dates: reviewRange{"2026-11-01", "2026-11-30"}}
	node, definitions, err := manager.buildTools(ctx)
	if err != nil || len(definitions) != 3 {
		t.Fatalf("build tools: %v, definitions: %d", err, len(definitions))
	}
	replies, err := node.Invoke(ctx, &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
		{ID: "unknown", Type: "function", Function: schema.FunctionCall{Name: "unknown", Arguments: "{}"}},
		{ID: "invalid", Type: "function", Function: schema.FunctionCall{Name: "search_trades", Arguments: "{"}},
		{ID: "valid", Type: "function", Function: schema.FunctionCall{Name: "search_trades", Arguments: `{"from":"2026-01-01"}`}},
	}})
	if err != nil || len(replies) != 3 {
		t.Fatalf("tool batch: %v, replies: %v", err, replies)
	}
	for i, id := range []string{"unknown", "invalid", "valid"} {
		if replies[i].Role != schema.Tool || replies[i].ToolCallID != id {
			t.Fatalf("unmatched reply: %+v", replies[i])
		}
	}
	if !strings.Contains(replies[0].Content, "未知复盘工具") || !strings.Contains(replies[1].Content, "查询参数格式无效") ||
		len(manager.queries) != 1 || manager.queries[0].Filter.From != "2026-11-01" {
		t.Fatalf("unexpected replies or query audit: %v, %+v", replies, manager.queries)
	}
}
