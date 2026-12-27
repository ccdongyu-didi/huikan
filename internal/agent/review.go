package agent

import (
	"context"
	"errors"
	"regexp"
)

var tradeReviewName = regexp.MustCompile("(?i)\\b(?:skill-)?trade-review\\b|QuantSkills")
var localReviewRequest = regexp.MustCompile(`(?i)^\s*(?:请|帮我|用|使用|运行|调用|\s)*(?:\$?(?:skill-)?trade-review|QuantSkills|交易复盘|复盘)(?:\s|一下|复盘|已平仓|期权|交易|我的|的|表现|[。！])*$`)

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
	samples := make([]ReviewSample, len(rows))
	for i, m := range rows {
		samples[i] = ReviewSample{m.Trade.Asset, m.Trade.Side, m.Trade.NetPnL}
	}
	out.Text, err = s.options.Review(ctx, samples)
	return out, err
}

// Only the dimensions used by the offline rules leave the Go process.
type ReviewSample struct {
	Asset     string  `json:"variety"`
	Direction string  `json:"direction"`
	PnL       float64 `json:"realized_pnl"`
}
