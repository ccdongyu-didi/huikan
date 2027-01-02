package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Only confirmed, unambiguous defaults can supply a tool parameter.
// Derive them from the original text on each request, including legacy memories.
type setting struct{ Key, Value, Label string }

var settingRules = []struct {
	pattern *regexp.Regexp
	setting setting
}{
	{regexp.MustCompile(`(k线|图表|买卖点|日k).*逐日明细|逐日明细.*(k线|图表|买卖点|日k)`), setting{"mode", "detail", "K 线 · 逐日明细"}},
	{regexp.MustCompile(`(交易|查询|平仓).*(今年|本年)|(今年|本年).*交易`), setting{"period", "year", "交易范围 · 今年"}},
	{regexp.MustCompile(`(交易|查询|平仓).*全部历史|全部历史.*交易`), setting{"period", "all", "交易范围 · 全部历史"}},
	{regexp.MustCompile(`净盈亏.*(升序|从低到高|从小到大)`), setting{"order", "pnl_asc", "净盈亏 · 升序"}},
	{regexp.MustCompile(`净盈亏(排序|降序|从高到低|从大到小)`), setting{"order", "pnl_desc", "净盈亏 · 降序"}},
	{regexp.MustCompile(`(平仓日|日期).*降序`), setting{"order", "date_desc", "平仓日 · 降序"}},
}
var unsafeDefault = regexp.MustCompile("不|未|从未|避免|关闭|不要|无须|禁止|取消|别用|如果|仅当|假如|可能|是否|或者|[?？]")

func memorySetting(item Item) setting {
	text := strings.ToLower(strings.Join(strings.Fields(item.Body), ""))
	if unsafeDefault.MatchString(text) || (!strings.Contains(text, "默认") && item.Kind != "偏好") {
		return setting{}
	}
	var found setting
	for _, r := range settingRules {
		if r.pattern.MatchString(text) {
			if found.Key != "" {
				return setting{}
			}
			found = r.setting
		}
	}
	return found
}

type decision struct {
	settings       map[string]setting
	tools, sources []string
	model          bool
}

func newAgentDecision(items []Item) *decision {
	d := &decision{settings: map[string]setting{}}
	for _, v := range items {
		setting := memorySetting(v)
		if setting.Key != "" && d.settings[setting.Key].Key == "" {
			d.settings[setting.Key] = setting
		}
	}
	return d
}

func (d *decision) tool(name string) {
	if d != nil && !slices.Contains(d.tools, name) {
		d.tools = append(d.tools, name)
	}
}

func (d *decision) source(text string) {
	if d != nil && !slices.Contains(d.sources, text) {
		d.sources = append(d.sources, text)
	}
}

func (d *decision) choose(key, explicit, proposed, fallback string) string {
	value, origin := fallback, "系统默认"
	if proposed != "" {
		value, origin = proposed, "模型参数"
	}
	if v := d.settings[key]; v.Key != "" {
		value, origin = v.Value, "长期偏好"
	}
	if explicit != "" {
		value, origin = explicit, "本次要求"
	}
	for _, rule := range settingRules {
		if rule.setting.Key == key && rule.setting.Value == value {
			d.source(origin + " · " + rule.setting.Label)
			break
		}
	}
	return value
}

func (in Input) resolvePeriod(p *plan) {
	q := in.Question
	switch {
	case in.period.from != "":
		p.From, p.To, p.Months = in.period.from, in.period.to, 0
	case p.From == "" && p.To == "" && p.Months == 0 || (in.decision != nil && in.decision.model && !otherPeriod.MatchString(q) && in.decision.settings["period"].Key != ""):
		var page struct{ From, To string }
		json.Unmarshal(in.Page, &page)
		if page.From != "" && page.To != "" {
			p.From, p.To, p.Months = page.From, page.To, 0
			return
		}
		if in.Scope != nil && followWords.MatchString(q) && in.Scope.From != "" {
			p.From, p.To, p.Months = in.Scope.From, in.Scope.To, 0
			return
		}
		if in.decision == nil {
			return
		}
		setting := in.decision.settings["period"]
		if setting.Key == "" {
			return
		}
		p.From, p.To, p.Months = "0001-01-01", in.Today, 0
		if setting.Value == "year" {
			p.From = in.Today[:4] + "-01-01"
		}
		in.decision.source("长期偏好 · " + setting.Label)
	}
}

func (in Input) finish(p plan, out Reply) (Reply, error) {
	d := in.decision
	switch out.Action {
	case "chart", "locate":
		d.tool("交易查询")
		if out.Action == "chart" {
			d.tool("买卖点")
			mode := ""
			if strings.Contains(in.Question, "逐日明细") {
				mode = "detail"
			}
			out.Mode = d.choose("mode", mode, "", "detail")
		} else {
			d.tool("定位交易")
		}
	case "trades", "check":
		if out.ResultKind != "" {
			d.tool("筛选交易记录")
			break
		}
		d.tool("交易列表")
		if out.Action == "check" {
			d.tool("核对理念")
		}
		order := ""
		if strings.Contains(in.Question, "净盈亏") {
			order = "pnl_desc"
			if strings.Contains(in.Question, "升序") || strings.Contains(in.Question, "从低到高") {
				order = "pnl_asc"
			}
		} else if strings.Contains(in.Question, "日期降序") {
			order = "date_desc"
		}
		if p.Order != "date_desc" && p.Order != "pnl_desc" && p.Order != "pnl_asc" {
			p.Order = ""
		}
		out.Order = d.choose("order", order, p.Order, "")
	case "overview":
		d.tool("打开总览")
	case "selected":
		d.tool("定位交易")
	}
	if len(out.Evidence) == 0 {
		for _, c := range out.Charts {
			out.Evidence = append(out.Evidence, c.Stamp)
			if c.Unknown {
				out.Missing++
			}
		}
	}
	if out.Scope != nil && len(out.Keys) > 0 && len(out.Keys) <= 12 {
		out.Scope.Stamps = slices.Clone(out.Evidence)
		out.Scope.Keys = slices.Clone(out.Keys)
		if p.Index > 0 && in.Scope != nil {
			out.Scope = in.Scope
		}
	}
	if len(d.tools) > 0 {
		path := "本地"
		if d.model {
			path = "DeepSeek"
		}
		out.Trace = path + " · " + strings.Join(d.tools, " → ")
		if len(d.sources) > 0 {
			out.Trace += "\n" + strings.Join(d.sources, "\n")
		}
	}
	return out, nil
}

var ordinalTrade = regexp.MustCompile(`第\s*([一二三四五六七八九十]+|[0-9]+)\s*笔`)
var priorSet = regexp.MustCompile("这些|这几笔|刚才的|上述|这批|它们|这三笔")

func tradeIndex(q string) int {
	m := ordinalTrade.FindStringSubmatch(q)
	if m == nil {
		return 0
	}
	n, e := strconv.Atoi(m[1])
	if e != nil {
		n = slices.Index([]string{"", "一", "二", "三", "四", "五", "六", "七", "八", "九", "十", "十一", "十二"}, m[1])
	}
	if n < 1 {
		return -1
	}
	return n
}

func (s *Service) previousMatches(ctx context.Context, in Input) ([]match, error) {
	if in.Scope == nil || len(in.Scope.Keys) == 0 || len(in.Scope.Keys) > 12 {
		return nil, errors.New("当前会话没有可引用的交易，请先查询")
	}
	r := *in.Scope
	if in.filters.Side != "" && in.filters.Side != r.Side || in.filters.OptionType != "" && in.filters.OptionType != r.OptionType {
		return nil, errors.New("方向或期权类型与上次结果不同，请重新查询")
	}
	if in.Account != "" && in.Account != r.Account {
		return nil, errors.New("账户已切换，请重新查询")
	}
	rows, err := s.transactions(ctx, r, false)
	if err != nil {
		return nil, errors.New("无法核对历史交易")
	}
	byKey := map[string]Transaction{}
	for _, t := range rows {
		byKey[t.Key] = t
	}
	matches := []match{}
	for i, key := range r.Keys {
		t, ok := byKey[key]
		if !ok || len(r.Stamps) != len(r.Keys) || r.Stamps[i] == "" || r.Stamps[i] != t.Stamp {
			return nil, fmt.Errorf("第 %d 笔交易已变化，请重新查询", i+1)
		}
		matches = append(matches, match{t, key, r})
		delete(byKey, key)
	}
	return matches, nil
}
