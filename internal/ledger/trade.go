package ledger

import (
	"errors"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

type Trade struct {
	ID           string   `json:"id"`
	Asset        string   `json:"asset"`
	Market       string   `json:"market"`
	OptionType   string   `json:"optionType"`
	Side         string   `json:"side"`
	Date         string   `json:"date"`
	Strike       float64  `json:"strike"`
	Expiration   string   `json:"expiration"`
	Entry        float64  `json:"entry,omitempty"`
	Exit         float64  `json:"exit"`
	Quantity     float64  `json:"quantity"`
	Multiplier   float64  `json:"multiplier"`
	Fees         float64  `json:"fees"`
	Note         string   `json:"note"`
	IBKRRealized *float64 `json:"ibkrRealized,omitempty"`
	OpenDate     string   `json:"openDate,omitempty"`
	OpenedAt     string   `json:"openedAt,omitempty"`
	IBKRCloseID  string   `json:"ibkrCloseId,omitempty"`
	IBKROpenID   string   `json:"ibkrOpenId,omitempty"`
}

func Validate(item *Trade, today time.Time) error {
	item.Asset = strings.TrimSpace(item.Asset)
	item.Market = strings.TrimSpace(item.Market)
	item.Note = strings.TrimSpace(item.Note)
	if item.Market == "" {
		item.Market = "美股期权"
	}
	if !ValidID(item.ID) ||
		utf8.RuneCountInString(item.Asset) < 1 || utf8.RuneCountInString(item.Asset) > 24 ||
		utf8.RuneCountInString(item.Market) > 30 ||
		utf8.RuneCountInString(item.Note) > 300 ||
		(item.OptionType != "call" && item.OptionType != "put") ||
		(item.Side != "long" && item.Side != "short") ||
		!finite(item.Strike) || item.Strike <= 0 ||
		(item.IBKRRealized == nil && (!finite(item.Entry) || item.Entry <= 0)) ||
		!finite(item.Exit) || item.Exit < 0 ||
		!finite(item.Quantity) || item.Quantity <= 0 || item.Quantity != math.Trunc(item.Quantity) ||
		!finite(item.Multiplier) || item.Multiplier <= 0 || item.Multiplier != math.Trunc(item.Multiplier) ||
		!finite(item.Fees) {
		return errors.New("期权记录包含无效字段")
	}
	date, err := time.Parse("2006-01-02", item.Date)
	if err != nil || date.Format("2006-01-02") != item.Date || item.Date > today.Format("2006-01-02") {
		return errors.New("平仓日期无效或晚于今天")
	}
	if item.OpenDate != "" {
		open, err := time.Parse(time.DateOnly, item.OpenDate)
		if err != nil || open.After(date) {
			return errors.New("开仓日期无效或晚于平仓日期")
		}
	}
	expiration, err := time.Parse("2006-01-02", item.Expiration)
	if err != nil || expiration.Format("2006-01-02") != item.Expiration || item.Expiration < item.Date {
		return errors.New("到期日无效或早于平仓日期")
	}
	return nil
}

func ValidID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, char := range id {
		if !(char >= 'a' && char <= 'z') &&
			!(char >= 'A' && char <= 'Z') &&
			!(char >= '0' && char <= '9') &&
			char != '-' && char != '_' && char != '.' {
			return false
		}
	}
	return true
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
