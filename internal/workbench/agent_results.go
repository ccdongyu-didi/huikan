package workbench

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var recentCount = regexp.MustCompile(`(?:最近|最新|近)\s*(` + agentDigits + `)\s*笔`)
var requestedChart = regexp.MustCompile(`(?i)买卖点|日\s*k|k\s*线|日线|画图|图上|画出|画出来`)
var requestedList = regexp.MustCompile(`筛选|过滤|交易记录中显示|交易记录中列出|打开交易记录|在交易记录.*展示`)
var groupedQuestion = regexp.MustCompile(`哪个标的|哪些标的|按标的|每个标的|哪个股票|标的排名|胜率|合计|总共|汇总`)

func resultAction(q string) string {
	switch {
	case strings.Contains(q, "不要") || strings.Contains(q, "不用") || strings.Contains(q, "只看排名"):
		return ""
	case requestedChart.MatchString(q):
		return "chart"
	case requestedList.MatchString(q):
		return "trades"
	case strings.Contains(q, "定位"):
		return "locate"
	}
	return ""
}

func tradeResults(q string, p agentPlan, rows []agentMatch, r agentRange) (agentReply, error) {
	if p.Limit < 1 || p.Limit > 12 {
		return agentReply{}, errors.New("请指定 1 到 12 笔交易")
	}
	kind, label := "trade_ranking", "已平仓亏损 · 净盈亏升序"
	switch p.Sort {
	case "largest_gain":
		label = "已平仓盈利 · 净盈亏降序"
	case "recent":
		kind, label = "recent_trades", "最近交易 · 平仓日降序"
	case "largest_loss":
	default:
		return agentReply{}, errors.New("请明确交易排序方式")
	}
	out := agentReply{ResultKind: kind, Sort: p.Sort, Requested: p.Limit, Matched: len(rows), Scope: &r, From: r.From, To: r.To, Account: r.Account, Asset: r.Asset}
	out.Text = r.label() + "\n" + label
	if len(rows) == 0 {
		out.Text += " · 没有匹配的已平仓交易。"
		return out, nil
	}
	out.Action = resultAction(q)
	selected := rows[:min(len(rows), p.Limit)]
	cards := agentTargets(selected, out.Action, p.Limit)
	out.Keys, out.Charts, out.Samples = cards.Keys, cards.Charts, cards.Samples
	if len(selected) == 1 && p.Limit == 1 {
		out.Scope = cards.Scope
		out.Asset = cards.Asset
	}
	for _, m := range selected {
		out.PnL += m.Trade.NetPnL
	}
	if len(rows) < p.Limit {
		out.Text += fmt.Sprintf(" · 只有 %d 笔符合条件。", len(rows))
	} else {
		out.Text += fmt.Sprintf(" · 共 %d 笔，展示前 %d 笔", len(rows), len(selected))
	}
	return out, nil
}

// A result ID is scoped to one model call chain. Only the server constructs cards.
type agentCandidates map[string]agentReply

func (c agentCandidates) selectResult(id string) (agentPlan, string, error) {
	if id == "" && len(c) == 1 {
		for k := range c {
			id = k
		}
	}
	result, ok := c[id]
	if !ok {
		return agentPlan{}, "", errors.New("无法确认要展示的交易结果，请明确范围后重新查询")
	}
	return agentPlan{resolved: &result}, "", nil
}

func (c agentCandidates) add(in agentInput, p agentPlan, rows []agentMatch, r agentRange) (string, error) {
	q := in.Question
	if groupedQuestion.MatchString(q) || compoundRank.MatchString(q) {
		return "", nil
	}
	if expected, ok := localTradePlan(in); ok && expected.Action == "results" {
		if expected.Sort != p.Sort || expected.Asset != "" && !strings.EqualFold(expected.Asset, r.Asset) {
			return "", nil
		}
		p.Limit = expected.Limit
	} else if p.Limit == 0 {
		return "", nil
	}
	result, err := tradeResults(q, p, rows, r)
	if err != nil {
		return "", err
	}
	id := fmt.Sprintf("result-%d", len(c)+1)
	c[id] = result
	return id, nil
}
