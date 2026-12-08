package main

import (
	"encoding/json"
	"errors"
)

type reviewToolHandler func(reviewFilter, []reviewClosing) (any, error)

// A tool's model-facing schema and local handler are registered together.
type reviewTool struct {
	name, description string
	schema            map[string]any
	handler           reviewToolHandler
	filterDates       bool
}

var reviewTools = registerReviewTools()

// Each manager is scoped to one review request and its transaction snapshot.
type reviewToolManager struct {
	dates    reviewRange
	closings []reviewClosing
}

func (manager reviewToolManager) definitions() []any {
	definitions := make([]any, 0, len(reviewTools))
	for _, tool := range reviewTools {
		definitions = append(definitions, map[string]any{"type": "function", "function": map[string]any{
			"name": tool.name, "description": tool.description, "parameters": tool.schema,
		}})
	}
	return definitions
}

func registerReviewTools() []reviewTool {
	type params = map[string]any
	str := params{"type": "string"}
	enum := func(values ...string) params { return params{"type": "string", "enum": values} }
	filters := func() params {
		return params{"asset": str, "from": str, "to": str, "side": enum("long", "short"), "optionType": enum("call", "put")}
	}
	tool := func(name, description string, handler reviewToolHandler, filterDates bool, properties params, required ...string) reviewTool {
		schema := params{"type": "object", "properties": properties, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		return reviewTool{name, description, schema, handler, filterDates}
	}
	search, group := filters(), filters()
	search["sort"] = enum("recent", "largest_loss", "largest_gain")
	search["offset"] = params{"type": "integer", "minimum": 0}
	group["groupBy"] = enum("asset", "side", "optionType", "month", "expiration", "assetSide", "sideOptionType", "assetSideOptionType")
	return []reviewTool{
		tool("search_trades", "筛选当前复盘范围的平仓；返回完整汇总（含平均持有天数、开仓时到期天数和有效样本数），以及最多 12 笔带 ref、行权价和权利金的平仓；用 nextOffset 继续查阅。日期用 YYYY-MM-DD。", searchReviewTrades, true, search),
		tool("group_trades", "按平仓月份、合约到期日 (expiration)、标的、多空或期权类型汇总。每组含平均持有天数、开仓时平均剩余到期天数及各自有效样本数。也支持标的×多空 (assetSide)、多空×期权类型 (sideOptionType)、标的×多空×期权类型 (assetSideOptionType)。日期用 YYYY-MM-DD。", groupReviewTrades, true, group, "groupBy"),
		tool("get_trade", "按已出现的 ref 查看一笔平仓及其开仓批次。", getReviewTrade, false, params{"ref": str}, "ref"),
	}
}

func (manager reviewToolManager) execute(call reviewToolCall) (reviewMessage, *reviewQuery, error) {
	var tool *reviewTool
	for i := range reviewTools {
		if reviewTools[i].name == call.Function.Name {
			tool = &reviewTools[i]
			break
		}
	}
	filter, err := decodeReviewFilter(call.Function.Arguments)
	if tool == nil {
		err = errors.New("未知复盘工具")
	}
	var result any
	if err == nil {
		// 筛选日期取用户复盘范围与工具请求的交集。单笔查询也只查本轮加载的交易。
		if tool.filterDates {
			filter.From = max(filter.From, manager.dates.From)
			if filter.To == "" {
				filter.To = manager.dates.To
			} else {
				filter.To = min(filter.To, manager.dates.To)
			}
		}
		result, err = tool.handler(filter, manager.closings)
	}
	var query *reviewQuery
	if err != nil {
		// 把可纠正的工具错误交回模型，让它在查询预算内调整参数。
		result = map[string]string{"error": err.Error()}
	} else {
		query = &reviewQuery{Tool: call.Function.Name, Filter: filter, Count: 1}
		if resultMap, ok := result.(map[string]any); ok {
			query.Count = resultMap["stats"].(reviewStats).Count
		}
	}
	payload, err := json.Marshal(result)
	if err != nil {
		return reviewMessage{}, nil, err
	}
	return reviewMessage{Role: "tool", ToolCallID: call.ID, Content: string(payload)}, query, nil
}
