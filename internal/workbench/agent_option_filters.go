package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Side describes the opening position, independently of the option right.
type agentOptionFilters struct {
	Side       string `json:"side,omitempty"`
	OptionType string `json:"option_type,omitempty"`
}

var (
	closeOrder        = regexp.MustCompile(`(?i)\b(?:buy|sell)\s+to\s+close\b|买入平仓|卖出平仓`)
	reservedSymbol    = regexp.MustCompile(`(?i)^(?:LONG|SHORT|CALLS?|PUTS?|BUY|SELL|TOP[0-9]*|DTE)$`)
	explicitTicker    = regexp.MustCompile(`(?i)\$([a-z][a-z0-9.-]{0,12})\b`)
	longOption        = regexp.MustCompile(`(?i)\b(?:long|buy)(?:\s+to\s+open)?\b|多头|做多|买方|买入开仓|买入期权|买入?(?:看涨|看跌|认购|认沽|call|put)`)
	shortOption       = regexp.MustCompile(`(?i)\b(?:short|sell)(?:\s+to\s+open)?\b|空头|做空|卖方|卖出开仓|卖出期权|卖出?(?:看涨|看跌|认购|认沽|call|put)`)
	callOption        = regexp.MustCompile(`(?i)\bcalls?\b|看涨期权|认购(?:期权)?|买入?看涨|卖出?看涨`)
	putOption         = regexp.MustCompile(`(?i)\bputs?\b|看跌期权|认沽(?:期权)?|买入?看跌|卖出?看跌`)
	marketView        = regexp.MustCompile(`看多|看空|偏多|偏空|看涨|看跌`)
	negatedOption     = regexp.MustCompile(`(?i)(?:排除|不含|不要|除了|非|不包括|剔除)\s*(?:long|short|call|put|多头|空头|买方|卖方|买入|卖出|做多|做空|看涨|看跌|认购|认沽)`)
	optionList        = regexp.MustCompile(`^(?:请|帮我|列出|筛选|查询|查看|展示|显示|打开|所有|全部|我的|的|已平仓|交易记录|交易列表|交易表现|交易|期权|记录|在|中|[，。？、,?\s])*$`)
	unsupportedOption = []struct {
		name  string
		match *regexp.Regexp
	}{
		{"Delta", regexp.MustCompile(`(?i)delta|δ`)},
		{"DTE", regexp.MustCompile(`(?i)dte|剩余到期|距到期`)},
		{"持仓天数", regexp.MustCompile(`(?:持有|持仓|拿了|持股|持单).{0,10}[0-9一二三四五六七八九十]+\s*(?:天|日|周|个月)|日内交易`)},
		{"合约张数", regexp.MustCompile(agentDigits + `\s*张`)},
		{"盈亏比例", regexp.MustCompile(`收益率|亏损率|盈亏比例|回报率|[0-9]\s*[%％]`)},
		{"盈亏金额", regexp.MustCompile(`(?:盈利|亏损|净盈亏|亏了|赚了|金额)\s*(?:超过|大于|小于|至少|低于|高于|不超过|不少于|[<>≥≤])\s*[-$]?\s*[0-9一二三四五六七八九十]|[0-9]\s*(?:美元|美金|USD)|\$\s*[0-9]`)},
	}
)

func (f agentOptionFilters) active() bool { return f.Side != "" || f.OptionType != "" }

func parseOptionTerms(q string) (agentOptionFilters, string, error) {
	var f agentOptionFilters
	// Explicit $ codes, including reserved words, are handled separately.
	rest := explicitTicker.ReplaceAllString(q, " ")
	terms := rest
	long, short := longOption.MatchString(rest), shortOption.MatchString(rest)
	call, put := callOption.MatchString(rest), putOption.MatchString(rest)
	if closeOrder.MatchString(rest) {
		return f, "", errors.New("请按开仓方向指定 Long 或 Short，平仓买卖方向与开仓方向相反")
	}
	if long && short || call && put || negatedOption.MatchString(rest) {
		return f, "", errors.New("请一次指定一个开仓方向（Long 或 Short）和一个期权类型（Call 或 Put），也可以省略其中一项")
	}
	if long {
		f.Side = "long"
	} else if short {
		f.Side = "short"
	}
	if call {
		f.OptionType = "call"
	} else if put {
		f.OptionType = "put"
	}
	for _, re := range []*regexp.Regexp{longOption, shortOption, callOption, putOption} {
		rest = re.ReplaceAllString(rest, " ")
	}
	if marketView.MatchString(rest) {
		return f, "", errors.New("请明确开仓方向 Long（买入）或 Short（卖出），或指定 Call／Put。仅凭行情观点无法确定交易方向")
	}
	if f.active() || strings.Contains(q, "交易") || rankCount.MatchString(q) || recentCount.MatchString(q) || lossWords.MatchString(q) || gainWords.MatchString(q) {
		for _, rule := range unsupportedOption {
			if rule.match.MatchString(terms) {
				return f, "", fmt.Errorf("暂不支持按%s筛选，未执行查询。请移除该条件后重试", rule.name)
			}
		}
	}
	return f, rest, nil
}

// Tool-provided filters may fill gaps, but may never reverse an explicit request.
func (f agentOptionFilters) apply(p *agentPlan) error {
	if p.Side != "" && p.Side != "long" && p.Side != "short" || p.OptionType != "" && p.OptionType != "call" && p.OptionType != "put" {
		return errors.New("开仓方向或期权类型无效")
	}
	if f.Side != "" && p.Side != "" && p.Side != f.Side || f.OptionType != "" && p.OptionType != "" && p.OptionType != f.OptionType {
		return errors.New("查询条件与本次指定的方向或类型冲突，请重新查询")
	}
	if f.Side != "" {
		p.Side = f.Side
	}
	if f.OptionType != "" {
		p.OptionType = f.OptionType
	}
	return nil
}

func decodeAgentTool(raw string, p *agentPlan) error {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !json.Valid([]byte(raw)) {
		return errors.New("工具参数无效")
	}
	return decoder.Decode(p)
}
