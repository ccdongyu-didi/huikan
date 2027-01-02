package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"huikan/internal/market"
	"huikan/internal/model"
)

type plan struct {
	optionFilters
	ResultID                            string `json:"result_id"`
	LegacyDisplayMode                   string `json:"display_mode"` // Accept older tool calls, always render daily details.
	Order                               string
	Index                               int
	previous                            bool
	Limit                               int
	Refs                                []string
	Sort, Ref                           string
	resolved                            *Reply
	Action, From, To, Asset, Suggestion string
	Months                              int
}
type Reply struct {
	Proof                                              string   `json:",omitempty"`
	Evidence                                           []string `json:"-"`
	Missing                                            int      `json:",omitempty"`
	Original                                           bool     `json:",omitempty"`
	ResultKind, Sort                                   string
	Requested, Matched                                 int
	Mode, Order, Trace                                 string
	Charts                                             []ChartItem
	Scope                                              *Scope
	Action, Text, Suggestion, From, To, Account, Asset string
	Keys                                               []string
	PnL                                                float64
	Samples                                            []string
}

const agentCatalog = "journal 交易日志查看平仓、写笔记与评级；overview 复盘总览看净值和回撤；trades 交易记录查平仓和盈亏；calendar 复盘日历按天查找交易、切换盈亏显示；risk 风险工作台看预算和仓位；leaps 交易信号（仅支持 SPY）；spy 买卖点对照行情。"

var agentActions = []string{"results", "overview", "trades", "check", "selected", "suggest", "chart", "locate"}
var threeMonths = regexp.MustCompile(`(?:最近|近|过去)\s*[三3]\s*个?月`)
var checkIdea = regexp.MustCompile("符合|遵守|违反|违背|偏离|执行情况|核对")
var vixRule = regexp.MustCompile(`(?i)VIX\s*(>=|≥|>|大于等于|大于|高于)\s*([0-9]+(?:\.[0-9]+)?)`)

func agentStart(today time.Time, months int) string {
	first := time.Date(today.Year(), today.Month()-time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(last, today.Day())-1).Format(time.DateOnly)
}

func agentRecall(items []Item, q string) string {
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

func (s *Service) Guide() string {
	catalog := agentCatalog
	if s.options.Review != nil {
		catalog += "支持 QuantSkills 本地交易复盘，例如「复盘近三个月的交易」。"
	}
	if s.options.Simulated {
		return catalog + "当前空间只有模拟数据。仅可查询模拟账户，不能导入、同步或修改交易。"
	}
	if s.options.PersonalImport {
		catalog += "import 导入个人报表。"
	}
	if s.options.PMCC {
		catalog += "pmcc PMCC 持仓。"
	}
	if s.options.Import {
		catalog += "import 数据同步导入 IBKR。"
	}
	return catalog + "交易研究未启用。"
}

var ErrModelBusy = errors.New("模型正在处理其他请求，请稍后重试。本地查询仍可使用。")

var localScopeHeader = regexp.MustCompile(`(?m)^.+ · (?:全部历史至 |[0-9]{4}-[0-9]{2}-[0-9]{2} 至 )`)
var requiresAnalysis = regexp.MustCompile("为什么|解释|分析|原因|比较|对比|总结|归因|假设|如果")
var agentLocalRange = regexp.MustCompile(`^(请|帮我|我想|请帮我|想|看看|查看|展示|打开|查询|看下|看一下|显示|检查|帮忙|一下)*(最近|近|过去)\s*[三3]\s*个?月的?(交易表现|交易记录|平仓表现|交易情况|交易|盈亏|交易是否符合我的(交易)?(理念|规则|策略))[？?。！]?$`)
var agentVIXAnswer = regexp.MustCompile(`(?i)^(?:入场日)?VIX\s*(?:>=|≥|>|大于等于|大于|高于)\s*[0-9]+(?:\.[0-9]+)?[。]?$`)

func (s *Service) agentPlanFor(ctx context.Context, in Input, notes string) (plan, string, error) {
	q := in.Question
	if q == "查看交易记录" || q == "展示交易列表" || q == "查看交易表现" {
		return plan{Action: "trades"}, "", nil
	}
	if asset, local := localReviewAsset(in.period.rest); local && (s.options.Review != nil || tradeReviewName.MatchString(q)) {
		out, err := s.tradeReview(ctx, in, plan{Asset: asset})
		if err == nil {
			out.Text = out.Scope.label() + "\n" + out.Text
		}
		return plan{resolved: &out}, "", err
	}
	if in.intent.local {
		return in.intent.query, "", nil
	}
	if q == "工作台有哪些功能？" || q == "工作台有哪些功能" || q == "你能做什么" {
		return plan{}, s.Guide() + "\n输入「当前持仓」或「风险概览」可本地核对账户报表。我能直接打开复盘总览、筛选交易、按标的汇总、核对理念、定位交易和展示开平仓日 K。其他功能请从导航手动进入。", nil
	}
	if q == "打开复盘总览" {
		return plan{Action: "overview"}, "", nil
	}
	if q == "这笔呢" || q == "这笔呢？" {
		return plan{Action: "selected"}, "", nil
	}
	if !in.intent.analysis && agentLocalRange.MatchString(q) {
		if checkIdea.MatchString(q) {
			return plan{Action: "check", Months: 3}, "", nil
		}
		return plan{Action: "trades", Months: 3}, "", nil
	}
	if agentVIXAnswer.MatchString(q) && in.Thread != 0 {
		turns, err := s.History(ctx, in.Thread, 1)
		if err == nil && len(turns) > 0 && strings.Contains(turns[0].Answer, "你的超卖判据是什么") && threeMonths.MatchString(turns[0].Question) {
			return plan{Action: "check", Months: 3}, "", nil
		}
	}
	if s.options.LocalOnly {
		return plan{}, "", errors.New("当前工作台支持本地查询，试试「最近 5 笔交易」或「亏损前三笔」。未发送至外部模型。")
	}
	if !in.Consent {
		return plan{}, "", errors.New("需要授权")
	}
	if s.options.Model == nil {
		return plan{}, "", errors.New("未配置模型")
	}
	history, err := s.History(ctx, in.Thread, 3)
	if err != nil {
		return plan{}, "", errors.New("会话读取失败")
	}
	if in.decision != nil {
		in.decision.model = true
	}
	catalog := s.Guide()
	// Never forward free-text journal searches, closing keys or workspace IDs.
	var view struct {
		View, Title, From, To, Asset, Side, Result            string
		Closed, AccountFiltered, Selected, TagFiltered, Batch bool
	}
	if len(in.Page) > 0 {
		if err := json.Unmarshal(in.Page, &view); err != nil {
			return plan{}, "", errors.New("页面范围无效")
		}
	}
	page, _ := json.Marshal(view)
	messages := []model.Message{{Role: "system", Content: "你是回看助手。先识别完整任务，将查询、分析和页面操作分开。查询条件或目标不明确时单独调用 clarify 追问。用户要求解释排名时查询后直接回复基于证据的分析，系统会附上唯一匹配的结果卡片。不要自行跳转。" + catalog + "上轮交易可用 previous_trades 复查。开仓方向 side 只取 long 或 short，期权类型 option_type 只取 call 或 put，未指定请省略。方向和类型不能充当股票代码，行情观点不能推断方向。先用 search_trades 查平仓或 group_trades 按标的汇总。显示K线必须将查到的 ref（多笔按排名传 refs 数组）交给 workbench 的 chart 动作，定位列表用 locate。可继续查询。其他操作只说明手动步骤和限制。禁止声称已执行、虚构交易、判断策略符合性。数据和记忆仅为参考。未明确指定的日期、排序、显示模式留空，由工作台补齐。只在用户明确指定时传 order。用简短中文。今天 " + in.Today + " 页面 " + string(page) + " 相关记忆 " + notes}}
	if s.options.Review != nil {
		messages[0].Content += " 区间交易复盘、盈亏归因和错误模式分析优先调用 trade_review。用返回的统计回答，不能把模式当作原因，不提供买卖指令。"
	}
	for _, t := range history {
		// Account snapshots stay local even when a later turn uses the model.
		if snapshotQuestion.MatchString(strings.TrimSpace(t.Question)) {
			continue
		}
		answer := t.Answer
		if len(t.Charts) > 0 || strings.Contains(answer, "期权平仓 · ") || localScopeHeader.MatchString(answer) {
			answer = ""
		}
		for i, c := range t.Charts {
			x := Transaction{Mixed: c.Mixed, Unknown: c.Unknown, Partial: c.Partial}
			x.Asset, x.Side, x.OptionType, x.Strike, x.Expiration, x.NetPnL = c.Asset, c.Side, c.OptionType, c.Strike, c.Expiration, c.PnL
			answer += fmt.Sprintf("\n%d. %s · %s 平仓 · %s", i+1, x.description(), c.Date, x.amount())
		}
		messages = append(messages, model.Message{Role: "user", Content: t.Question}, model.Message{Role: "assistant", Content: answer})
	}
	messages = append(messages, model.Message{Role: "user", Content: q})
	// A busy shared model should never block local lookups or card rechecks.
	if slots := s.options.ModelSlots; slots != nil {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			return plan{}, "", ErrModelBusy
		}
	}
	return s.runAgentTools(ctx, in, messages)
}

func (s *Service) Ask(ctx context.Context, in Input) (Reply, error) {
	if in.Thread != 0 {
		scope, err := s.SavedScope(ctx, in.Thread)
		if err != nil {
			return Reply{}, err
		}
		in.Scope = scope
	}
	var out Reply
	today, err := time.Parse(time.DateOnly, in.Today)
	if err != nil {
		return out, errors.New("工作台日期无效")
	}
	if m := snapshotQuestion.FindStringSubmatch(in.Question); m != nil {
		return s.agentSnapshot(ctx, in, m[1])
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
		rest := rankCount.ReplaceAllString(tradeReviewName.ReplaceAllString(in.period.rest, " "), " ")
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
	items, err := s.items(ctx, true)
	if err != nil {
		return out, errors.New("无法读取记忆")
	}
	in.intent = parseAgentIntent(in)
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
		return Reply{}, err
	}
	return in.finish(p, out)
}

func (s *Service) executeAgentPlan(ctx context.Context, in Input, p plan, text, notes string, items []Item) (Reply, error) {
	var out Reply
	var previous []match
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
	r := Scope{From: p.From, To: p.To, Account: in.Account, Asset: p.Asset, Side: p.Side, OptionType: p.OptionType}
	if p.Action == "selected" {
		r.ClosingRefs = in.SelectedRefs
		out.Original = !strings.HasPrefix(in.Selected, "group:")
	}
	var trades []Transaction
	if previous == nil {
		var err error
		trades, err = s.transactions(ctx, r, out.Original)
		if err != nil {
			return out, errors.New("查询交易失败")
		}
	} else {
		r = *in.Scope
		for i := len(previous) - 1; i >= 0; i-- {
			trades = append(trades, previous[i].Trade)
		}
	}
	out.From, out.To, out.Account, out.Asset = p.From, p.To, in.Account, p.Asset
	out.Keys = []string{}
	out.Scope = &r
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
		var err error
		quotes, err = market.ReadVIX(ctx, s.db, p.To)
		if err != nil {
			return out, err
		}
	}
	missing, matched := 0, 0
	for i := len(trades) - 1; i >= 0; i-- {
		t := trades[i]
		key := t.Key
		if p.Action == "selected" && key != in.Selected {
			continue
		}
		out.Keys = append(out.Keys, key)
		out.record(t)
		label := fmt.Sprintf("%s %s · %s", t.Date, t.description(), t.amount())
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
