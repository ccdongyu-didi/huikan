package agent

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var tradeReviewName = regexp.MustCompile("(?i)\\b(?:skill-)?trade-review\\b|QuantSkills")
var localReviewRequest = regexp.MustCompile(`(?i)^\s*(?:请|帮我|用|使用|运行|调用|\s)*(?:\$?(?:skill-)?trade-review|QuantSkills|交易复盘|复盘)(?:\s|一下|复盘|已平仓|期权|交易|我的|的|表现|[。！])*$`)

// A ticker must not turn an otherwise local review into a model request.
func localReviewAsset(raw string) (string, bool) {
	if localReviewRequest.MatchString(raw) {
		return "", true
	}
	text := strings.ToUpper(tradeReviewName.ReplaceAllString(raw, "复盘"))
	codes := tickerWord.FindAllString(text, -1)
	if len(codes) != 1 || reservedSymbol.MatchString(codes[0]) {
		return "", false
	}
	rest := strings.Replace(text, codes[0], "", 1)
	return codes[0], localReviewRequest.MatchString(strings.ReplaceAll(rest, "$", ""))
}
func (s *Service) tradeReview(ctx context.Context, in Input, p plan) (Reply, error) {
	if s.options.Review == nil {
		return Reply{}, errors.New("未安装 QuantSkills 交易复盘，请按 README 配置本地环境")
	}
	p.Action, p.Sort = "search", ""
	rows, r, err := s.agentMatches(ctx, in, p)
	if err != nil {
		return Reply{}, err
	}
	in.decision.tool("QuantSkills 交易复盘")
	out := Reply{Scope: &r}
	if len(rows) == 0 {
		out.Text = "没有匹配的已平仓交易。"
		return out, nil
	}
	samples := make([]ReviewSample, 0, len(rows))
	for _, m := range rows {
		t := m.Trade
		if t.Unknown {
			out.Missing++
			continue
		}
		asset, direction := t.Asset, t.Side
		if len(t.ByAsset) > 1 {
			asset = "多标的"
		}
		if len(t.BySide) > 1 {
			direction = "多方向"
		}
		samples = append(samples, ReviewSample{Asset: asset, Direction: direction, PnL: t.NetPnL, ByAsset: t.ByAsset, BySide: t.BySide})
	}
	if len(samples) > 0 {
		out.Text, err = s.options.Review(ctx, samples)
	} else {
		out.Text = "没有盈亏已知的交易，无法计算胜率。"
	}
	if out.Missing > 0 {
		out.Text += fmt.Sprintf("\n另有 %d 笔盈亏未知，未计入复盘。", out.Missing)
	}
	return out, err
}

// Only the dimensions used by the offline rules leave the Go process.
type ReviewSample struct {
	ByAsset   map[string]float64 `json:"by_variety"`
	BySide    map[string]float64 `json:"by_direction"`
	Asset     string             `json:"variety"`
	Direction string             `json:"direction"`
	PnL       float64            `json:"realized_pnl"`
}
