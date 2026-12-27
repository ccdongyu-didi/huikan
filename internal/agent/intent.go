package agent

import (
	"regexp"
	"strings"
)

// Parse once. A partially understood query constrains model results but is
// insufficient to authorize a shortcut.
type intent struct {
	query                                    plan
	display                                  string
	local, analysis, aggregate, noNavigation bool
}

var priorShortcut = regexp.MustCompile(`(?i)^(?:这次用|全景|逐日明细|请|帮我|打开|展示|显示|查看|画出|画图|出来|都|把|其中|交易|的|我|是否|理念|规则|策略|吗|图|上|[，。？、,?\s])*$`)
var noDisplay = regexp.MustCompile(`(?i)(?:不要|不用|别|无需)(?:打开|展示|显示|跳转到?)?(?:画图|看图|买卖点|图表|K线图?|交易记录|跳转|定位)|只看排名`)

// Only consume known modifiers after extracting the period, filters and rank.
// Unconsumed text can change the meaning of the whole request.
var shortcutWords = regexp.MustCompile(`(?i)^(?:[，。？！、,.?!\s]|请|帮我|找出|找到|列出|查询|查看|看看|看|显示|展示|打开|筛选|过滤|定位|交易记录|交易列表|交易表现|交易|已平仓|平仓|期权|记录|我的|的|一笔|笔|排行(?:榜)?|排名|哪个标的|哪个股票|所有|全部|出来|放到|并|把|在|中|上|图|买入和平仓点|开平仓点|这次用|全景|逐日明细)*$`)

func parseAgentIntent(in Input) intent {
	q := in.Question
	rest := noDisplay.ReplaceAllString(in.period.rest, " ")
	in.period.rest = rest
	p, known := localTradePlan(in)
	i := intent{
		query:        p,
		analysis:     requiresAnalysis.MatchString(q),
		aggregate:    groupedQuestion.MatchString(rest) || compoundRank.MatchString(rest),
		noNavigation: noDisplay.MatchString(q) || strings.Contains(q, "不要") || strings.Contains(q, "不用"),
	}
	if !i.noNavigation {
		i.display = ResultAction(q)
	}
	if !i.analysis && !i.noNavigation && (priorSet.MatchString(q) || ordinalTrade.MatchString(q)) {
		remaining := q
		for _, token := range []*regexp.Regexp{priorSet, ordinalTrade} {
			remaining = token.ReplaceAllString(remaining, " ")
		}
		remaining = checkIdea.ReplaceAllString(StripChartRequest(remaining), " ")
		if priorShortcut.MatchString(remaining) && len(ordinalTrade.FindAllString(q, 2)) <= 1 {
			index := tradeIndex(q)
			switch {
			case priorSet.MatchString(q) && checkIdea.MatchString(q):
				i.query = plan{Action: "check", previous: true}
				i.local = true
			case i.display == "chart" || index != 0 && strings.Contains(q, "打开"):
				i.query = plan{Action: "chart", Index: index, previous: true}
				i.local = true
			}
			if i.local {
				return i
			}
		}
	}
	if i.analysis || !known || i.noNavigation && p.Action != "results" {
		return i
	}
	for _, token := range []*regexp.Regexp{rankCount, recentCount, lossWords, gainWords, profitWord, lossWord, followWords} {
		rest = token.ReplaceAllString(rest, " ")
	}
	rest = StripChartRequest(rest)
	if p.Asset != "" {
		rest = strings.ReplaceAll(rest, p.Asset, " ")
	}
	i.local = shortcutWords.MatchString(rest)
	return i
}
