package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

type agentRange struct {
	Keys                                                       []string
	From, To, Account, Asset, Side, OptionType, Result, Search string
}
type agentMatch struct {
	Trade reviewClosing
	Key   string
	Scope agentRange
}

var lossWords = regexp.MustCompile("亏损最[大多]|最大亏损|亏得最[多惨]|亏最多")
var gainWords = regexp.MustCompile("盈利最[大多]|最大盈利|赚得最多|赚最多")
var chartWords = regexp.MustCompile("(?i)k\\s*线|买卖点|日线|画图|图上")
var followWords = regexp.MustCompile("这个标的|该标的|其中|它的|这只|这笔|上述|刚才|这批|这些")
var tickerWord = regexp.MustCompile(`\b[A-Z][A-Z0-9.-]{1,12}\b`)
var otherPeriod = regexp.MustCompile(`[0-9一二三四五六七八九十半]+\s*个?[年月周天日]|今年|去年|本月|上月|本周|季度|昨天|今天|\d{4}-`)

var rankCount = regexp.MustCompile(`(?i)(?:top|前)\s*(` + agentDigits + ")")
var profitWord = regexp.MustCompile("盈利|获利|赚钱|收益")
var lossWord = regexp.MustCompile("亏损|亏钱|亏得")
var compoundRank = regexp.MustCompile("收益率|亏损率|百分比|回报率|按标的|每个|分别|不要|胜率|持仓时间|交易日|账户间")

func localTradePlan(in agentInput) (agentPlan, bool) {
	q := in.period.rest
	if q == "" && !in.filters.active() {
		q = in.Question
	}
	p := agentPlan{agentOptionFilters: in.filters, Action: "results", Limit: 1, Sort: "largest_loss"}
	if otherPeriod.MatchString(q) || compoundRank.MatchString(q) {
		return agentPlan{}, false
	}
	if count := rankCount.FindStringSubmatch(q); count != nil {
		if profitWord.MatchString(q) == lossWord.MatchString(q) || groupedQuestion.MatchString(q) || len(rankCount.FindAllString(q, 2)) > 1 {
			return agentPlan{}, false
		}
		p.Limit = agentNumber(count[1])
		q = rankCount.ReplaceAllString(q, "")
		if profitWord.MatchString(q) {
			p.Sort = "largest_gain"
		}
	} else if count := recentCount.FindStringSubmatch(q); count != nil && !groupedQuestion.MatchString(q) && !profitWord.MatchString(q) && !lossWord.MatchString(q) {
		p.Limit = agentNumber(count[1])
		p.Sort = "recent"
	} else if in.filters.active() && optionList.MatchString(tickerWord.ReplaceAllString(strings.ToUpper(q), "")) {
		p.Action = "trades"
	} else if strings.Contains(q, "交易") && (strings.Contains(q, "全部") || strings.Contains(q, "所有")) && followWords.MatchString(q) {
		return agentPlan{Action: "follow"}, true
	} else {
		if lossWords.MatchString(q) == gainWords.MatchString(q) {
			return agentPlan{}, false
		}
		if gainWords.MatchString(q) {
			p.Sort = "largest_gain"
		}
		if groupedQuestion.MatchString(q) || strings.Contains(q, "标的亏损最多") {
			p.Action = "group"
		}
	}
	if p.Limit < 1 || p.Limit > 12 {
		p.Limit = -1
	}
	p.Asset = tickerWord.FindString(q)
	if in.ticker != "" {
		p.Asset = in.ticker
	}
	return p, true
}

func (s *service) agentMatches(ctx context.Context, in agentInput, p agentPlan) ([]agentMatch, agentRange, error) {
	if err := in.filters.apply(&p); err != nil {
		return nil, agentRange{}, err
	}
	if in.ticker != "" {
		p.Asset = in.ticker
	} else if reservedSymbol.MatchString(p.Asset) {
		return nil, agentRange{}, errors.New("方向和期权类型不能作为标的，若要按同名代码查询请加 $")
	}
	in.resolvePeriod(&p)
	var page struct {
		From, To, Asset, Side, Result, Search string
		Batch                                 bool
	}
	if len(in.Page) > 0 {
		if err := json.Unmarshal(in.Page, &page); err != nil {
			return nil, agentRange{}, errors.New("页面范围无效")
		}
	}
	scope := agentRange{From: page.From, To: page.To, Asset: page.Asset, Account: in.Account, Side: page.Side, Result: page.Result, Search: page.Search}
	if followWords.MatchString(in.Question) && in.Scope != nil {
		prior := *in.Scope
		if scope.From == "" {
			scope.From, scope.To = prior.From, prior.To
		}
		if scope.Account == "" {
			scope.Account = prior.Account
		}
		if scope.Asset == "" {
			scope.Asset = prior.Asset
		}
		if scope.Side == "" || scope.Side == "all" {
			scope.Side = prior.Side
		}
		if scope.OptionType == "" {
			scope.OptionType = prior.OptionType
		}
		if scope.Result == "" || scope.Result == "all" {
			scope.Result = prior.Result
		}
		if scope.Search == "" {
			scope.Search = prior.Search
		}
	}
	if strings.Contains(in.Question, "全部历史") || strings.Contains(in.Question, "所有历史") {
		scope = agentRange{Account: in.Account}
		page.Batch = false
	}
	if page.Batch {
		return nil, scope, errors.New("当前批次有独立筛选，请先清除批次或指定全部历史")
	}
	if p.Asset != "" {
		scope.Asset = p.Asset
	}
	if p.Side != "" {
		scope.Side = p.Side
	}
	if p.OptionType != "" {
		scope.OptionType = p.OptionType
	}
	if p.Action == "follow" && scope.Asset == "" {
		return nil, scope, errors.New("请先指定标的")
	}
	if p.From != "" || p.To != "" {
		scope.From, scope.To = p.From, p.To
	}

	if p.Months < 0 || p.Months > 1200 {
		return nil, scope, errors.New("月份范围无效")
	}
	if p.Months > 0 {
		today, _ := time.Parse(time.DateOnly, in.Today)
		scope.From, scope.To = agentStart(today, p.Months), in.Today
	}
	if scope.From == "" {
		scope.From = "0001-01-01"
	}
	if scope.To == "" {
		scope.To = in.Today
	}
	_, a := time.Parse(time.DateOnly, scope.From)
	_, b := time.Parse(time.DateOnly, scope.To)
	if a != nil || b != nil || scope.From > scope.To {
		return nil, scope, errors.New("平仓范围无效")
	}
	if scope.Side == "all" {
		scope.Side = ""
	}
	if scope.Search != "" {
		if !regexp.MustCompile(`^[A-Za-z0-9.\-]+$`).MatchString(scope.Search) {
			return nil, scope, errors.New("请先清除笔记搜索或使用全部历史")
		}
	}
	data, err := s.queryClosingLots(ctx, reviewFilter{From: scope.From, To: scope.To, Asset: scope.Asset, Side: scope.Side, OptionType: scope.OptionType}, scope.Account, -1)
	if err != nil {
		return nil, scope, errors.New("加载平仓失败")
	}
	rows, keys := reviewClosings(data)
	matches := make([]agentMatch, 0, len(rows))
	for _, t := range rows {
		if scope.Search != "" && !strings.Contains(strings.ToUpper(t.Asset), strings.ToUpper(scope.Search)) {
			continue
		}
		if scope.Result == "win" && t.NetPnL <= 0 || scope.Result == "loss" && t.NetPnL >= 0 || scope.Result == "flat" && t.NetPnL != 0 {
			continue
		}
		matches = append(matches, agentMatch{t, keys[t.Ref], scope})
	}
	if p.Action == "group" {
		in.decision.tool("按标的汇总")
		filtered := make([]reviewClosing, len(matches))
		for i, m := range matches {
			filtered[i] = m.Trade
		}
		stats, e := groupReviewClosings(filtered, reviewFilter{GroupBy: "asset"})
		if e != nil {
			return nil, scope, e
		}
		matches = nil
		for asset, v := range stats {
			matches = append(matches, agentMatch{Trade: reviewClosing{Asset: asset, NetPnL: v.NetPnL}, Scope: scope})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		l, r := matches[i].Trade, matches[j].Trade
		if l.NetPnL == r.NetPnL || p.Sort == "" || p.Sort == "recent" {
			if l.Date != r.Date {
				return l.Date > r.Date
			}
			if l.Asset != r.Asset {
				return l.Asset < r.Asset
			}
			return l.Ref < r.Ref
		}
		if p.Sort == "largest_gain" {
			return l.NetPnL > r.NetPnL
		}
		return l.NetPnL < r.NetPnL
	})
	if p.Sort == "largest_gain" || p.Sort == "largest_loss" {
		n := 0
		for _, m := range matches {
			if p.Sort == "largest_gain" && m.Trade.NetPnL > 0 || p.Sort == "largest_loss" && m.Trade.NetPnL < 0 {
				matches[n] = m
				n++
			}
		}
		matches = matches[:n]
	}
	return matches, scope, nil
}

func (r agentRange) label() string {
	account := r.Account
	if account == "" {
		account = "全部账户"
	}
	dates := r.From + " 至 " + r.To
	if r.From == "0001-01-01" {
		dates = "全部历史至 " + r.To
	}
	side := map[string]string{"long": "Long（买入开仓）", "short": "Short（卖出开仓）"}[r.Side]
	right := map[string]string{"call": "Call", "put": "Put"}[r.OptionType]
	for _, v := range []string{r.Asset, side, right, r.Result, r.Search} {
		if v != "" && v != "all" {
			dates += " · " + v
		}
	}
	return account + " · " + dates
}
func agentTarget(m agentMatch, action string) agentReply {
	t := m.Trade
	r := m.Scope
	label := fmt.Sprintf("%s\n%s %s %s %.2f %s · %s 平仓 · 净盈亏 %.2f USD", r.label(), t.Asset, t.Side, t.OptionType, t.Strike, t.Expiration, t.Date, t.NetPnL)
	r.Asset = t.Asset
	return agentReply{Charts: []agentChartItem{agentCard(m)}, Action: action, Keys: []string{m.Key}, Samples: []string{label}, Text: m.Scope.label(), Scope: &r, Asset: t.Asset, PnL: t.NetPnL}
}

func agentTargets(rows []agentMatch, action string, requested int) agentReply {
	if len(rows) == 1 && requested == 1 {
		return agentTarget(rows[0], action)
	}
	r := rows[0].Scope
	out := agentReply{Action: action, Scope: &r}
	lines := []string{r.label(), fmt.Sprintf("共 %d 笔交易", len(rows))}
	if len(rows) < requested {
		lines[1] = fmt.Sprintf("只有 %d 笔符合条件。", len(rows))
	}
	for i, m := range rows {
		t := m.Trade
		label := fmt.Sprintf("%d. %s %s %s %.2f 到期 %s · %s 平仓 · %.2f USD", i+1, t.Asset, t.Side, t.OptionType, t.Strike, t.Expiration, t.Date, t.NetPnL)

		out.Keys = append(out.Keys, m.Key)
		out.Samples = append(out.Samples, label)
		out.Charts = append(out.Charts, agentCard(m))
	}
	out.Text = strings.Join(lines, "\n")
	return out
}

func (s *service) resolveAgentTrade(ctx context.Context, in agentInput, p agentPlan) (agentReply, error) {
	in.decision.tool("交易查询")
	if p.Limit < 0 {
		return agentReply{}, errors.New("请指定 1 到 12 笔交易")
	}
	rows, r, err := s.agentMatches(ctx, in, p)
	if err != nil {
		return agentReply{}, err
	}
	if p.Action == "results" {
		return tradeResults(in.Question, p, rows, r)
	}
	if len(rows) == 0 {
		return agentReply{Scope: &r, Text: r.label() + " · 没有匹配的已平仓交易。"}, nil
	}
	if p.Action == "group" {
		t := rows[0].Trade
		label := r.label()
		r.Asset = t.Asset
		return agentReply{PnL: t.NetPnL, Text: fmt.Sprintf("%s\n%s 合计净盈亏 %.2f USD", label, t.Asset, t.NetPnL), Scope: &r}, nil
	}
	if p.Action == "follow" {
		out := agentReply{Action: "trades", From: r.From, To: r.To, Asset: r.Asset, Account: r.Account, Scope: &r}
		for _, m := range rows {
			out.Keys = append(out.Keys, m.Key)
			out.PnL += m.Trade.NetPnL
			if len(out.Samples) < 12 {
				out.Samples = append(out.Samples, fmt.Sprintf("%s %s · %.2f USD", m.Trade.Date, m.Trade.Asset, m.Trade.NetPnL))
			}
		}
		return out, nil
	}
	return agentTarget(rows[0], p.Action), nil
}

func agentTool(name, description string, props map[string]any, required ...string) any {
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return map[string]any{"type": "function", "function": map[string]any{"name": name, "description": description, "parameters": schema}}
}
func agentDefinitions() []any {
	str := map[string]string{"type": "string"}
	query := map[string]any{
		"side":        map[string]any{"type": "string", "enum": []string{"long", "short"}, "description": "开仓方向，买入 long，卖出 short"},
		"option_type": map[string]any{"type": "string", "enum": []string{"call", "put"}, "description": "期权类型，与开仓方向独立"},
		"asset":       str, "from": str, "to": str, "months": map[string]string{"type": "integer"}}
	tools := []any{}
	for _, spec := range [][2]string{{"search_trades", "查询平仓，返回最多12个真实引用 ref"}, {"group_trades", "按标的汇总净盈亏"}} {
		props := map[string]any{"sort": map[string]any{"type": "string", "enum": []string{"largest_loss", "largest_gain", "recent"}}}
		if spec[0] == "search_trades" {
			props["limit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 12, "description": "仅最终逐笔排名或最近N笔指定，汇总和中间查询不填"}
		}
		for k, v := range query {
			props[k] = v
		}
		tools = append(tools, agentTool(spec[0], spec[1]+"。日期 YYYY-MM-DD，未指定沿用当前范围或全部历史。", props, "sort"))
	}
	tools = append(tools, agentTool("previous_trades", "按原始顺序核对当前会话上一组交易。用于跨轮追问，返回可用于画图的临时 ref。", map[string]any{}))
	query["action"] = map[string]any{"type": "string", "enum": agentActions}
	query["display_mode"] = map[string]any{"type": "string", "enum": []string{"detail", "fit"}}
	query["order"] = map[string]any{"type": "string", "enum": []string{"date_desc", "pnl_asc", "pnl_desc"}}
	query["ref"] = str
	query["refs"] = map[string]any{"type": "array", "items": str, "maxItems": 12}
	query["suggestion"] = str
	query["result_id"] = str
	return append(tools, agentTool("workbench", "逐笔明细用 results 和本轮 search_trades 的 result_id 返回，只有用户明确要求才导航。chart 展示开平仓日K、locate 定位交易，必须提供 search_trades 或 previous_trades 的 ref，多笔画图请按排名提供 refs 数组。trades 展示列表，check 核对理念，suggest 建议记忆。", query, "action"))
}

func (s *service) runAgentTools(ctx context.Context, in agentInput, key string, messages []reviewMessage) (agentPlan, string, error) {
	refs := map[string]agentMatch{}
	candidates := agentCandidates{}
	var scope *agentRange
	bad := errors.New("不支持该操作或交易引用无效")
	for round := 0; round < 5; round++ {
		resp, err := sendDeepSeek(ctx, deepSeekClient, deepSeekChatURL, key, envOr("DEEPSEEK_MODEL", "deepseek-flash"), messages, agentDefinitions(), "auto")
		if err != nil {
			return agentPlan{}, "", errors.New("DeepSeek 连接失败，可重试或使用快捷操作")
		}
		msg, err := readDeepSeekRound(resp.Body, func(string) error { return nil })
		resp.Body.Close()
		if err != nil {
			return agentPlan{}, "", errors.New("模型回复不完整，请重试")
		}
		if len(msg.ToolCalls) == 0 {
			expected, known := localTradePlan(in)
			if len(candidates) > 0 || (known && expected.Action == "results" && scope != nil) {
				return candidates.selectResult("")
			}
			return agentPlan{resolved: &agentReply{Text: msg.Content, Scope: scope}}, msg.Content, nil
		}
		if msg.ToolCalls[0].Function.Name == "workbench" {
			var selection agentPlan
			if decodeAgentTool(msg.ToolCalls[0].Function.Arguments, &selection) != nil || in.filters.apply(&selection) != nil {
				return agentPlan{}, "", bad
			}
			if selection.Action == "results" {
				if len(msg.ToolCalls) != 1 || selection.ResultID == "" || selection.Ref != "" || len(selection.Refs) > 0 {
					return agentPlan{}, "", bad
				}
				return candidates.selectResult(selection.ResultID)
			}
			if len(candidates) > 0 && (selection.Action == "chart" || selection.Action == "locate" || selection.Action == "trades") {
				chosen, _, err := candidates.selectResult(selection.ResultID)
				if err != nil {
					return agentPlan{}, "", err
				}
				for _, call := range msg.ToolCalls {
					var a agentPlan
					if call.Function.Name != "workbench" || decodeAgentTool(call.Function.Arguments, &a) != nil || in.filters.apply(&a) != nil || a.Action != selection.Action {
						return agentPlan{}, "", bad
					}
					for _, ref := range append(a.Refs, a.Ref) {
						if ref != "" {
							if m, ok := refs[ref]; !ok || !slices.Contains(chosen.resolved.Keys, m.Key) {
								return agentPlan{}, "", bad
							}
						}
					}
				}
				return chosen, "", nil
			}
			if selection.Action == "chart" && resultAction(in.Question) != "chart" || selection.Action == "locate" && resultAction(in.Question) != "locate" {
				return agentPlan{}, "", bad
			}
			first := selection
			if first.Action == "chart" {
				var targets []agentMatch
				seen := map[string]bool{}
				for _, call := range msg.ToolCalls {
					var c agentPlan
					if call.Function.Name != "workbench" || decodeAgentTool(call.Function.Arguments, &c) != nil || in.filters.apply(&c) != nil || c.Action != "chart" {
						return first, "", bad
					}
					ids := c.Refs
					if c.Ref != "" {
						ids = append([]string{c.Ref}, ids...)
					}
					if len(ids) == 0 {
						return first, "", errors.New("图表缺少交易引用，请先查询交易")
					}
					for _, id := range ids {
						m, ok := refs[id]
						if !ok {
							return first, "", errors.New("图表引用不在本次查询结果中，请重新查询")
						}
						if !seen[id] {
							targets = append(targets, m)
							seen[id] = true
						}
					}
				}
				if len(targets) > 12 {
					return first, "", errors.New("一次最多展示 12 笔交易")
				}
				reply := agentTargets(targets, "chart", len(targets))
				first.resolved = &reply
				return first, "", nil
			}
		}
		if len(msg.ToolCalls) > 4 {
			return agentPlan{}, "", bad
		}
		messages = append(messages, msg)
		for _, call := range msg.ToolCalls {
			var p agentPlan
			if decodeAgentTool(call.Function.Arguments, &p) != nil {
				return p, "", bad
			}
			switch call.Function.Name {
			case "workbench":
				if len(msg.ToolCalls) != 1 {
					return p, "", bad
				}
				if p.Action == "locate" {
					m, ok := refs[p.Ref]
					if !ok {
						return p, "", bad
					}
					result := agentTarget(m, p.Action)
					p.resolved = &result
				} else if !slices.Contains(agentActions, p.Action) {
					return p, "", bad
				}
				return p, "", nil
			case "search_trades", "group_trades", "previous_trades":
				var rows []agentMatch
				var r agentRange
				var e error
				if call.Function.Name == "previous_trades" {
					rows, e = s.previousMatches(ctx, in)
					if e != nil {
						return p, "", e
					}
					r = *in.Scope
					in.decision.tool("上次交易")
				} else {
					in.decision.tool("交易查询")
					if p.Sort != "largest_loss" && p.Sort != "largest_gain" && p.Sort != "recent" {
						return p, "", bad
					}
					p.Action = "search"
					if call.Function.Name == "group_trades" {
						p.Action = "group"
					}
					rows, r, e = s.agentMatches(ctx, in, p)
				}
				if e != nil {
					return p, "", e
				}
				brief := []reviewClosing{}
				for _, m := range rows[:min(12, len(rows))] {
					if m.Key != "" {
						refs[m.Trade.Ref] = m
					}
					brief = append(brief, m.Trade)
				}
				scope = &r
				if call.Function.Name == "group_trades" && len(rows) > 0 {
					r.Asset = rows[0].Trade.Asset
				}
				if call.Function.Name == "search_trades" {
					r.Keys = nil
					for _, m := range rows[:min(12, len(rows))] {
						r.Keys = append(r.Keys, m.Key)
					}
				}
				resultID := ""
				if call.Function.Name == "search_trades" {
					resultID, e = candidates.add(in, p, rows, r)
					if e != nil {
						return p, "", e
					}
				}
				body, _ := json.Marshal(map[string]any{"result_id": resultID, "side": r.Side, "option_type": r.OptionType, "count": len(rows), "results": brief, "from": r.From, "to": r.To})
				messages = append(messages, reviewMessage{Role: "tool", ToolCallID: call.ID, Content: string(body)})
			default:
				return p, "", bad
			}
		}
	}
	return agentPlan{}, "", errors.New("已达到五轮调用上限，未执行页面操作")
}
