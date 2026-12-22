package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type agentPlan struct {
	agentOptionFilters
	ResultID                            string `json:"result_id"`
	Mode                                string `json:"display_mode"`
	Order                               string
	Index                               int
	previous                            bool
	Limit                               int
	Refs                                []string
	Sort, Ref                           string
	resolved                            *agentReply
	Action, From, To, Asset, Suggestion string
	Months                              int
}
type agentReply struct {
	ResultKind, Sort                                   string
	Requested, Matched                                 int
	Mode, Order, Trace                                 string
	Charts                                             []agentChartItem
	Scope                                              *agentRange
	Action, Text, Suggestion, From, To, Account, Asset string
	Keys                                               []string
	PnL                                                float64
	Samples                                            []string
}

const agentCatalog = "overview 复盘总览看净值和回撤；trades 交易记录查平仓和盈亏；calendar 盈亏日历按天查看；risk 风险工作台看预算和仓位；review 复盘助手深入归因；pmcc PMCC 持仓；leaps 抄底信号；market 市场温度；spy 买卖点对照行情。"

var agentActions = []string{"results", "overview", "trades", "check", "selected", "suggest", "chart", "locate"}
var threeMonths = regexp.MustCompile(`(?:最近|近|过去)\s*[三3]\s*个?月`)
var checkIdea = regexp.MustCompile("符合|遵守|违反|违背|偏离|执行情况|核对")
var vixRule = regexp.MustCompile(`(?i)VIX\s*(>=|≥|>|大于等于|大于|高于)\s*([0-9]+(?:\.[0-9]+)?)`)

func agentStart(today time.Time, months int) string {
	first := time.Date(today.Year(), today.Month()-time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(last, today.Day())-1).Format(time.DateOnly)
}

func agentRecall(items []agentItem, q string) string {
	var lines []string
	for _, item := range items {
		if memorySetting(item).Key != "" {
			continue
		}
		match := item.Kind == "偏好" || strings.Contains(q, item.Kind) || strings.Contains(q, "记忆") ||
			((item.Kind == "理念" || item.Kind == "规则") && checkIdea.MatchString(q))
		for _, word := range strings.FieldsFunc(q, func(r rune) bool { return strings.ContainsRune(" ，。？、的我和", r) }) {
			if len([]rune(word)) >= 2 && strings.Contains(item.Body, word) {
				match = true
			}
		}
		if match {
			lines = append(lines, item.Kind+" · "+item.Body)
		}
		if len(lines) >= 8 {
			break
		}
	}
	return strings.Join(lines, "\n")
}

func (s *service) agentGuide() string {
	catalog := agentCatalog
	if strings.Contains(string(indexHTML), `data-view="import"`) {
		catalog += "import 数据同步导入 IBKR。"
	}
	if os.Getenv("HUIKAN_RESEARCH") == "1" && strings.Contains(string(indexHTML), `data-view="research"`) {
		return catalog + "交易研究可手动打开。"
	}
	return catalog + "交易研究未启用。"
}

var requiresAnalysis = regexp.MustCompile("为什么|解释|分析原因|比较|对比|总结|归因|假设|如果")
var agentLocalRange = regexp.MustCompile(`^(请|帮我|我想|请帮我|想|看看|查看|展示|打开|查询|看下|看一下|显示|检查|帮忙|分析一下|一下)*(最近|近|过去)\s*[三3]\s*个?月的?(交易表现|交易记录|平仓表现|交易情况|交易|盈亏|交易是否符合我的(交易)?(理念|规则|策略))[？?。！]?$`)
var agentVIXAnswer = regexp.MustCompile(`(?i)^(?:入场日)?VIX\s*(?:>=|≥|>|大于等于|大于|高于)\s*[0-9]+(?:\.[0-9]+)?[。]?$`)

func (s *service) agentPlanFor(ctx context.Context, in agentInput, notes string) (agentPlan, string, error) {
	q := in.Question
	if i := tradeIndex(q); i != 0 && (chartWords.MatchString(q) || strings.Contains(q, "打开")) {
		return agentPlan{Action: "chart", Index: i, previous: true}, "", nil
	}
	if priorSet.MatchString(q) && checkIdea.MatchString(q) {
		return agentPlan{Action: "check", previous: true}, "", nil
	}
	if priorSet.MatchString(q) && !requiresAnalysis.MatchString(q) && chartWords.MatchString(q) && !lossWords.MatchString(q) && !gainWords.MatchString(q) {
		return agentPlan{Action: "chart", previous: true}, "", nil
	}
	if q == "查看交易记录" || q == "展示交易列表" || q == "查看交易表现" {
		return agentPlan{Action: "trades"}, "", nil
	}
	if p, ok := localTradePlan(in); ok && !requiresAnalysis.MatchString(q) {
		return p, "", nil
	}
	if q == "工作台有哪些功能？" || q == "工作台有哪些功能" || q == "你能做什么" {
		return agentPlan{}, s.agentGuide() + "\n我能直接打开复盘总览、筛选交易、按标的汇总、核对理念、定位交易和展示开平仓日 K。其他功能请从导航手动进入。", nil
	}
	if q == "打开复盘总览" {
		return agentPlan{Action: "overview"}, "", nil
	}
	if q == "这笔呢" || q == "这笔呢？" {
		return agentPlan{Action: "selected"}, "", nil
	}
	if agentLocalRange.MatchString(q) {
		if checkIdea.MatchString(q) {
			return agentPlan{Action: "check", Months: 3}, "", nil
		}
		return agentPlan{Action: "trades", Months: 3}, "", nil
	}
	if agentVIXAnswer.MatchString(q) && in.Thread != 0 {
		turns, err := s.agentHistory(ctx, in.Thread, 1)
		if err == nil && len(turns) > 0 && strings.Contains(turns[0].Answer, "你的超卖判据是什么") && threeMonths.MatchString(turns[0].Question) {
			return agentPlan{Action: "check", Months: 3}, "", nil
		}
	}
	if !in.Consent {
		return agentPlan{}, "", errors.New("需要授权")
	}
	key := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY"))
	if key == "" {
		b, _ := os.ReadFile("data/deepseek.key")
		key = strings.TrimSpace(string(b))
	}
	if key == "" {
		return agentPlan{}, "", errors.New("未配置 DeepSeek，可继续使用本地快捷操作和记忆")
	}
	history, err := s.agentHistory(ctx, in.Thread, 3)
	if err != nil {
		return agentPlan{}, "", errors.New("会话读取失败")
	}
	if in.decision != nil {
		in.decision.model = true
	}
	catalog := s.agentGuide()
	messages := []reviewMessage{{Role: "system", Content: "你是回看助手。" + catalog + "上轮交易可用 previous_trades 复查。开仓方向 side 只取 long 或 short，期权类型 option_type 只取 call 或 put，未指定请省略。方向和类型不能充当股票代码，行情观点不能推断方向。先用 search_trades 查平仓或 group_trades 按标的汇总。显示K线必须将查到的 ref（多笔按排名传 refs 数组）交给 workbench 的 chart 动作，定位列表用 locate。可继续查询。其他操作只说明手动步骤和限制。禁止声称已执行、虚构交易、判断策略符合性。数据和记忆仅为参考。未明确指定的日期、排序、显示模式留空，由工作台补齐。只在用户明确指定时传 display_mode 和 order。用简短中文。今天 " + in.Today + " 页面 " + string(in.Page) + " 相关记忆 " + notes}}
	for _, t := range history {
		answer := t.Answer
		for i, c := range t.Charts {
			answer += fmt.Sprintf("\n%d. %s %s %s %.2f %s · %s 平仓 · %.2f USD", i+1, c.Asset, c.Side, c.OptionType, c.Strike, c.Expiration, c.Date, c.PnL)
		}
		messages = append(messages, reviewMessage{Role: "user", Content: t.Question}, reviewMessage{Role: "assistant", Content: answer})
	}
	messages = append(messages, reviewMessage{Role: "user", Content: q})
	return s.runAgentTools(ctx, in, key, messages)
}

func (s *service) askAgent(ctx context.Context, owner int64, in agentInput) (agentReply, error) {
	var out agentReply
	today, err := time.Parse(time.DateOnly, in.Today)
	if err != nil {
		return out, errors.New("工作台日期无效")
	}
	in.period, err = parseAgentPeriod(in.Question, today)
	if err != nil {
		return out, err
	}
	in.filters, in.period.rest, err = parseOptionTerms(in.period.rest)
	if err != nil {
		return out, err
	}
	if symbol := explicitTicker.FindStringSubmatch(in.Question); symbol != nil {
		in.ticker = strings.ToUpper(symbol[1])
	} else if in.filters.active() {
		// Remove ranking tokens before resolving an optional symbol, e.g. "spy short put TOP10".
		rest := rankCount.ReplaceAllString(in.period.rest, " ")
		codes := tickerWord.FindAllString(strings.ToUpper(rest), -1)
		for _, code := range codes {
			if reservedSymbol.MatchString(code) {
				continue
			}
			if in.ticker != "" && in.ticker != code {
				return out, errors.New("请一次查询一个标的")
			}
			in.ticker = code
		}
	}
	items, err := s.agentItems(ctx, owner, true)
	if err != nil {
		return out, errors.New("无法读取记忆")
	}
	in.decision = newAgentDecision(items)
	notes := agentRecall(items, in.Question)
	p, text, err := s.agentPlanFor(ctx, in, notes)
	if err != nil {
		return out, err
	}
	if err := in.filters.apply(&p); err != nil {
		return out, err
	}
	if in.ticker != "" {
		p.Asset = in.ticker
	}
	out, err = s.executeAgentPlan(ctx, in, p, text, notes, items)
	if err != nil {
		return agentReply{}, err
	}
	return in.finish(p, out)
}

func (s *service) executeAgentPlan(ctx context.Context, in agentInput, p agentPlan, text, notes string, items []agentItem) (agentReply, error) {
	var out agentReply
	var previous []agentMatch
	if p.previous {
		in.decision.tool("上次交易")
		matches, e := s.previousMatches(ctx, in)
		if e != nil {
			return out, e
		}
		if p.Index < 0 || p.Index > len(matches) {
			return out, errors.New("序号超出上次交易范围")
		}
		if p.Index > 0 {
			matches = matches[p.Index-1 : p.Index]
		}
		if p.Action == "chart" {
			return agentTargets(matches, "chart", len(matches)), nil
		}
		previous = matches
		p.From, p.To, p.Asset, in.Account = in.Scope.From, in.Scope.To, in.Scope.Asset, in.Scope.Account
	}
	if p.resolved != nil {
		return *p.resolved, nil
	}
	if p.Action == "results" || p.Action == "chart" || p.Action == "locate" || p.Action == "group" || p.Action == "follow" {
		return s.resolveAgentTrade(ctx, in, p)
	}
	out.Action, out.Text = p.Action, text
	switch p.Action {
	case "":
		return out, nil
	case "overview":
		return out, nil
	case "suggest":
		out.Suggestion = p.Suggestion
		out.Text = "建议记住以下内容，确认后保存。"
		return out, nil
	case "selected":
		if in.Selected == "" {
			return out, errors.New("请先点击一行交易")
		}
		p.From, p.To = "0001-01-01", "9999-12-31"
	}
	if p.Action != "selected" && !p.previous {
		in.resolvePeriod(&p)
	}
	if p.Months == 0 {
		p.Months = 3
	}
	if p.Months < 1 || p.Months > 1200 {
		return out, errors.New("月份范围无效")
	}
	if p.To == "" {
		p.To = in.Today
	}
	end, e := time.Parse(time.DateOnly, p.To)
	if p.From == "" {
		p.From = agentStart(end, p.Months)
	}
	if _, err := time.Parse(time.DateOnly, p.From); err != nil || e != nil || p.From > p.To {
		return out, errors.New("请检查平仓日期范围")
	}
	data, err := s.queryClosingLots(ctx, reviewFilter{From: p.From, To: p.To, Asset: p.Asset, Side: p.Side, OptionType: p.OptionType}, in.Account, -1)
	if err != nil {
		return out, errors.New("查询交易失败")
	}
	trades, refs := reviewClosings(data)
	if previous != nil {
		trades = nil
		for i := len(previous) - 1; i >= 0; i-- {
			trades = append(trades, previous[i].Trade)
		}
	}
	out.From, out.To, out.Account, out.Asset = p.From, p.To, in.Account, p.Asset
	out.Keys = []string{}
	if p.Action != "selected" {
		out.Scope = &agentRange{From: p.From, To: p.To, Asset: p.Asset, Account: in.Account, Side: p.Side, OptionType: p.OptionType}
	}
	if out.Scope != nil && p.active() && len(trades) == 0 && p.Action == "trades" {
		out.Text = out.Scope.label() + " · 没有匹配的已平仓交易。"
		out.Action = ""
		return out, nil
	}
	if p.Action == "check" {
		if !checkIdea.MatchString(in.Question) {
			notes = agentRecall(items, "核对理念 "+in.Question)
		}
		if notes == "" {
			notes = "暂无相关记忆"
		}
		out.Text = "参考记忆\n" + notes + "\n"
	}
	var rule []string
	criteria := ""
	for _, item := range items {
		if (item.Kind == "规则" || item.Kind == "理念") && strings.Contains(notes, item.Kind+" · "+item.Body) && agentVIXAnswer.MatchString(item.Body) {
			criteria += "\n" + item.Body
		}
	}
	if agentVIXAnswer.MatchString(in.Question) {
		criteria = in.Question
	}
	if matches := vixRule.FindAllStringSubmatch(criteria, -1); len(matches) == 1 {
		rule = matches[0]
	}
	quotes := make(map[string]float64)
	if p.Action == "check" && rule != nil && len(trades) > 0 {
		rows, e := s.db.QueryContext(ctx, "SELECT date,vix FROM leaps_daily WHERE date<=? AND vix IS NOT NULL", p.To)
		if e != nil {
			return out, errors.New("入场日行情读取失败")
		}
		defer rows.Close()
		for rows.Next() {
			var date string
			var value float64
			if rows.Scan(&date, &value) != nil {
				return out, errors.New("行情格式错误")
			}
			quotes[date] = value
		}
		if rows.Err() != nil {
			return out, errors.New("行情读取中断")
		}
	}
	missing, matched := 0, 0
	for i := len(trades) - 1; i >= 0; i-- {
		t := trades[i]
		key := refs[t.Ref]
		if p.Action == "selected" && key != in.Selected {
			continue
		}
		out.Keys = append(out.Keys, key)
		out.PnL += t.NetPnL
		label := fmt.Sprintf("%s %s %s · %.2f USD", t.Date, t.Asset, t.OptionType, t.NetPnL)
		if p.Action == "check" && rule != nil {
			date := t.Lots[0].OpenDate
			for _, lot := range t.Lots {
				if lot.OpenDate != date {
					date = ""
				}
			}
			v, ok := quotes[date]
			if date == "" || !ok {
				missing++
				label += " · 缺入场日行情"
			} else {
				threshold, _ := strconv.ParseFloat(rule[2], 64)
				hit := v > threshold || v == threshold && (rule[1] == ">=" || rule[1] == "≥" || rule[1] == "大于等于")
				verdict := "未达到"
				if hit {
					matched++
					verdict = "达到"
				}
				label += fmt.Sprintf(" · %s VIX %.2f %s", date, v, verdict)
			}
		}
		if len(out.Samples) < 12 {
			out.Samples = append(out.Samples, label)
		}
	}
	if len(out.Keys) == 0 && p.Action == "check" {
		out.Text += "没有样本，无法判断。"
		return out, nil
	}
	if p.Action == "selected" && len(out.Keys) == 0 {
		return out, errors.New("该笔交易已失效或不在范围内")
	}
	if p.Action == "check" {
		if rule == nil {
			out.Text += "无法判断。你的超卖判据是什么？目前可核对单一入场日 VIX 下限，例如 VIX ≥ 30。"
		} else {
			out.Text += fmt.Sprintf("仅核对入场日 %s，达到 %d 笔，未达到 %d 笔，日期不唯一或缺行情无法判断 %d 笔。", rule[0], matched, len(out.Keys)-matched-missing, missing)
		}
	}
	return out, nil
}
