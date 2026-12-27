package agent

import (
	"regexp"
	"strings"
)

var requestedChart = regexp.MustCompile(`(?i)买卖点|日\s*k|k\s*线|日线|画图|图上|画出|画出来`)
var requestedList = regexp.MustCompile(`筛选|过滤|交易记录中显示|交易记录中列出|打开交易记录|在交易记录.*展示`)

func ResultAction(q string) string {
	switch {
	case requestedChart.MatchString(q):
		return "chart"
	case requestedList.MatchString(q):
		return "trades"
	case strings.Contains(q, "定位"):
		return "locate"
	}
	return ""
}

func StripChartRequest(q string) string { return requestedChart.ReplaceAllString(q, " ") }
