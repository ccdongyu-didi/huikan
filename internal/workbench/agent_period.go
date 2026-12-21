package workbench

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type agentPeriod struct{ from, to, rest string }

const agentDigits = "[0-9零一二两三四五六七八九十百千]+"
const fullAgentDate = `[0-9]{4}(?:-[0-9]{1,2}-[0-9]{1,2}|年[0-9]{1,2}月[0-9]{1,2}[日号]?)`

var dateSpan = regexp.MustCompile("(" + fullAgentDate + ")" + `\s*(?:至|到|~|～|—|-)\s*(` + fullAgentDate + ")")
var rollingSpan = regexp.MustCompile(`(?:最近|过去|近)\s*(半|` + agentDigits + `)\s*个?(天|日|周|月|年)`)
var calendarSpan = regexp.MustCompile(`([0-9]{4})年(?:\s*第?([一二三四0-9]+)季度|(` + agentDigits + `)月)?|(?:本|这|上)(?:个)?(?:周|月|季度|年)|今年|去年|今天|昨天|全部历史|所有历史`)
var dateSpace = regexp.MustCompile(`([0-9])\s+([年月日号])`)
var periodToken = regexp.MustCompile(dateSpan.String() + "|" + fullAgentDate + "|" + rollingSpan.String() + "|" + calendarSpan.String())
var invalidAgentPeriod = errors.New("请指定一个有效的平仓日期范围，起始日不能晚于结束日或今天")

func agentNumber(raw string) int {
	if n, err := strconv.Atoi(raw); err == nil {
		return n
	}
	total, digit, last := 0, 0, 10000
	for _, ch := range strings.ReplaceAll(raw, "两", "二") {
		if n, ok := map[rune]int{'零': 0, '一': 1, '二': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}[ch]; ok {
			if digit != 0 {
				return -1
			}
			digit = n
			continue
		}
		size := map[rune]int{'十': 10, '百': 100, '千': 1000}[ch]
		if size == 0 || size >= last {
			return -1
		}
		total += max(1, digit) * size
		digit, last = 0, size
	}
	return total + digit
}

func agentDate(raw string) (time.Time, error) {
	raw = strings.NewReplacer("年", "-", "月", "-", "日", "", "号", "").Replace(raw)
	return time.Parse("2006-1-2", raw)
}

func parseAgentPeriod(q string, today time.Time) (agentPeriod, error) {
	// Accept whitespace inside dates without joining separate tickers or keywords.
	q = dateSpace.ReplaceAllString(q, "$1$2")
	out := agentPeriod{rest: q}
	spans := periodToken.FindAllStringIndex(q, 2)
	if len(spans) == 0 {
		return out, nil
	}
	if len(spans) > 1 {
		return out, invalidAgentPeriod
	}
	i, j := spans[0][0], spans[0][1]
	token := q[i:j]
	out.rest = q[:i] + " " + q[j:]
	from, to := today, today
	switch {
	case dateSpan.MatchString(token):
		m := dateSpan.FindStringSubmatch(token)
		a, e := agentDate(m[1])
		b, f := agentDate(m[2])
		if e != nil || f != nil {
			return out, invalidAgentPeriod
		}
		from, to = a, b
	case rollingSpan.MatchString(token):
		m := rollingSpan.FindStringSubmatch(token)
		n, unit := agentNumber(m[1]), m[2]
		if m[1] == "半" && unit == "年" {
			n, unit = 6, "月"
		}
		if n <= 0 || n > 100000 {
			return out, invalidAgentPeriod
		}
		switch unit {
		case "天", "日":
			from = today.AddDate(0, 0, 1-n)
		case "周":
			from = today.AddDate(0, 0, 1-7*n)
		default:
			if unit == "年" {
				n *= 12
			}
			if n > 1200 {
				return out, invalidAgentPeriod
			}
			from, _ = time.Parse(time.DateOnly, agentStart(today, n))
		}
	case token == "全部历史" || token == "所有历史":
		from = time.Time{}
	case token == "今天":
	case token == "昨天":
		from = today.AddDate(0, 0, -1)
		to = from
	case strings.HasSuffix(token, "周"):
		from = today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
		if strings.HasPrefix(token, "上") {
			to = from.AddDate(0, 0, -1)
			from = from.AddDate(0, 0, -7)
		}
	case calendarSpan.FindString(token) == token:
		year, start, width := today.Year(), 1, 12
		m := calendarSpan.FindStringSubmatch(token)
		if m[1] != "" {
			year, _ = strconv.Atoi(m[1])
			if m[2] != "" {
				start, width = 3*agentNumber(m[2])-2, 3
			}
			if m[3] != "" {
				start, width = agentNumber(m[3]), 1
			}
		} else if strings.HasSuffix(token, "月") {
			start, width = int(today.Month()), 1
		} else if strings.HasSuffix(token, "季度") {
			start, width = (int(today.Month())-1)/3*3+1, 3
		}
		if start < 1 || start > 12 || year < 1 {
			return out, invalidAgentPeriod
		}
		from = time.Date(year, time.Month(start), 1, 0, 0, 0, 0, time.UTC)
		if strings.HasPrefix(token, "上") || token == "去年" {
			from = from.AddDate(0, -width, 0)
		}
		to = from.AddDate(0, width, -1)
	default:
		day, err := agentDate(token)
		if err != nil {
			return out, invalidAgentPeriod
		}
		from, to = day, day
	}
	if from.Year() < 1 || from.After(today) || from.After(to) {
		return out, invalidAgentPeriod
	}
	if to.After(today) {
		to = today
	}
	out.from, out.to = from.Format(time.DateOnly), to.Format(time.DateOnly)
	return out, nil
}
