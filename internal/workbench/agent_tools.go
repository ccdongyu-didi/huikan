package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

type agentRange struct{ From, To, Account, Asset, Side, Result, Search string }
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

func localTradePlan(in agentInput) (agentPlan, bool) {
	q := in.Question
	p := agentPlan{}
	if strings.Contains(q, "交易") && (strings.Contains(q, "全部") || strings.Contains(q, "所有")) {
		if followWords.MatchString(q) {
			p.Action = "follow"
			return p, true
		}
	}
	if !lossWords.MatchString(q) && !gainWords.MatchString(q) {
		return p, false
	}
	if otherPeriod.MatchString(threeMonths.ReplaceAllString(q, "")) || strings.Contains(q, "前十") || strings.Contains(q, "不要") || strings.Contains(q, "分别") {
		return p, false
	}
	p.Sort = "largest_loss"
	if gainWords.MatchString(q) {
		p.Sort = "largest_gain"
	}
	p.Action = "locate"
	if chartWords.MatchString(q) {
		p.Action = "chart"
	} else if strings.Contains(q, "哪个标的") || strings.Contains(q, "标的亏损最多") || strings.Contains(q, "哪个股票") {
		p.Action = "group"
	}
	p.Asset = tickerWord.FindString(q)
	return p, true
}

func (s *service) agentMatches(ctx context.Context, in agentInput, p agentPlan) ([]agentMatch, agentRange, error) {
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
	if p.Action == "follow" && scope.Asset == "" {
		return nil, scope, errors.New("请先指定标的")
	}
	if p.From != "" || p.To != "" {
		scope.From, scope.To = p.From, p.To
	}
	if threeMonths.MatchString(in.Question) {
		p.Months = 3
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
	data, err := s.queryClosingLots(ctx, reviewFilter{From: scope.From, To: scope.To, Asset: scope.Asset, Side: scope.Side}, scope.Account, -1)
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
	for _, v := range []string{r.Asset, r.Side, r.Result, r.Search} {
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
	return agentReply{Action: action, Keys: []string{m.Key}, Samples: []string{label}, Text: label, Scope: &r, Asset: t.Asset, PnL: t.NetPnL}
}
func (s *service) resolveAgentTrade(ctx context.Context, in agentInput, p agentPlan) (agentReply, error) {
	rows, r, err := s.agentMatches(ctx, in, p)
	if err != nil {
		return agentReply{}, err
	}
	if len(rows) == 0 {
		return agentReply{Text: r.label() + " · 没有匹配的已平仓交易。"}, nil
	}
	if p.Action == "group" {
		t := rows[0].Trade
		label := r.label()
		r.Asset = t.Asset
		return agentReply{Text: fmt.Sprintf("%s\n%s 合计净盈亏 %.2f USD", label, t.Asset, t.NetPnL), Scope: &r}, nil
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
	query := map[string]any{"asset": str, "from": str, "to": str, "months": map[string]string{"type": "integer"}}
	tools := []any{}
	for _, spec := range [][2]string{{"search_trades", "查询平仓，返回最多12个真实引用 ref"}, {"group_trades", "按标的汇总净盈亏"}} {
		props := map[string]any{"sort": map[string]any{"type": "string", "enum": []string{"largest_loss", "largest_gain", "recent"}}}
		for k, v := range query {
			props[k] = v
		}
		tools = append(tools, agentTool(spec[0], spec[1]+"。日期 YYYY-MM-DD，未指定沿用当前范围或全部历史。", props, "sort"))
	}
	query["action"] = map[string]any{"type": "string", "enum": []string{"overview", "trades", "check", "selected", "suggest", "chart", "locate"}}
	query["ref"] = str
	query["suggestion"] = str
	return append(tools, agentTool("workbench", "终止查询并执行动作。chart 展示开平仓日K、locate 定位交易，必须提供 search_trades 的 ref。trades 展示列表，check 核对理念，suggest 建议记忆。", query, "action"))
}

func (s *service) runAgentTools(ctx context.Context, in agentInput, key string, messages []reviewMessage) (agentPlan, string, error) {
	refs := map[string]agentMatch{}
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
			return agentPlan{resolved: &agentReply{Text: msg.Content, Scope: scope}}, msg.Content, nil
		}
		if len(msg.ToolCalls) > 4 {
			return agentPlan{}, "", bad
		}
		messages = append(messages, msg)
		for _, call := range msg.ToolCalls {
			var p agentPlan
			if json.Unmarshal([]byte(call.Function.Arguments), &p) != nil {
				return p, "", bad
			}
			switch call.Function.Name {
			case "workbench":
				if len(msg.ToolCalls) != 1 {
					return p, "", bad
				}
				if p.Action == "chart" || p.Action == "locate" {
					m, ok := refs[p.Ref]
					if !ok {
						return p, "", bad
					}
					result := agentTarget(m, p.Action)
					p.resolved = &result
				} else if !agentActions[p.Action] {
					return p, "", bad
				}
				return p, "", nil
			case "search_trades", "group_trades":
				if p.Sort != "largest_loss" && p.Sort != "largest_gain" && p.Sort != "recent" {
					return p, "", bad
				}
				p.Action = "search"
				if call.Function.Name == "group_trades" {
					p.Action = "group"
				}
				rows, r, e := s.agentMatches(ctx, in, p)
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
				if len(rows) > 0 {
					r.Asset = rows[0].Trade.Asset
				}
				body, _ := json.Marshal(map[string]any{"count": len(rows), "results": brief, "from": r.From, "to": r.To})
				messages = append(messages, reviewMessage{Role: "tool", ToolCallID: call.ID, Content: string(body)})
			default:
				return p, "", bad
			}
		}
	}
	return agentPlan{}, "", errors.New("已达到五轮调用上限，未执行页面操作")
}
