package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"
)

// Saved with a specific answer, never reconstructed from the latest thread scope.
type agentChartItem struct {
	Key, Asset, Date, Side, OptionType, Expiration string
	OpenDates                                      []string
	Strike, Quantity, PnL                          float64
}

func agentCard(m agentMatch) agentChartItem {
	t := m.Trade
	item := agentChartItem{Key: m.Key, Asset: t.Asset, Date: t.Date, Side: t.Side, OptionType: t.OptionType, Expiration: t.Expiration, Strike: t.Strike, Quantity: t.Quantity, PnL: t.NetPnL}
	for _, lot := range t.Lots {
		if lot.OpenDate != "" {
			item.OpenDates = append(item.OpenDates, lot.OpenDate)
		}
	}
	slices.Sort(item.OpenDates)
	item.OpenDates = slices.Compact(item.OpenDates)
	return item
}

type savedAgentCards struct {
	Account string
	Items   []agentChartItem
}

func (s *service) openAgentCard(ctx context.Context, owner int64, in agentInput) (agentReply, error) {
	var raw []byte
	var question string
	var saved savedAgentCards
	err := s.db.QueryRowContext(ctx, `SELECT c.body,t.question FROM agent_turn_cards c
 JOIN agent_turns t ON c.turn=t.id JOIN agent_threads h ON t.thread=h.id
 WHERE h.owner=? AND h.id=? AND t.id=?`, owner, in.Thread, in.ID).Scan(&raw, &question)
	if err != nil || json.Unmarshal(raw, &saved) != nil || in.Position < 1 || in.Position > len(saved.Items) {
		return agentReply{}, errors.New("当前会话中没有这张交易卡片")
	}
	if in.Target != "chart" && in.Target != "locate" {
		return agentReply{}, errors.New("不支持该卡片操作")
	}
	card := saved.Items[in.Position-1]
	data, err := s.queryClosingLots(ctx, reviewFilter{From: card.Date, To: card.Date, Asset: card.Asset}, saved.Account, -1)
	if err != nil {
		return agentReply{}, errors.New("无法核实交易，请稍后重试")
	}
	rows, refs := reviewClosings(data)
	for _, t := range rows {
		if refs[t.Ref] != card.Key {
			continue
		}
		current := agentCard(agentMatch{Trade: t, Key: card.Key})
		if current.Side != card.Side || current.Asset != card.Asset || current.Expiration != card.Expiration || current.OptionType != card.OptionType || current.Strike != card.Strike || current.Quantity != card.Quantity || math.Abs(current.PnL-card.PnL) >= 0.005 || !slices.Equal(current.OpenDates, card.OpenDates) {
			break
		}
		items, e := s.agentItems(ctx, owner, true)
		if e != nil {
			return agentReply{}, errors.New("无法读取图表偏好")
		}
		in.Question = question
		in.decision = newAgentDecision(items)
		return in.finish(agentPlan{}, agentReply{Action: in.Target, Keys: []string{card.Key}, Asset: t.Asset, PnL: t.NetPnL, Charts: []agentChartItem{current}})
	}
	return agentReply{}, errors.New("这笔交易已删除或数据已变化，请重新查询。")
}

func validAgentCards(in agentInput) bool {
	if len(in.Charts) == 0 {
		return true
	}
	if len(in.Charts) > 12 || in.Scope == nil {
		return false
	}
	for _, c := range in.Charts {
		if _, e := time.Parse(time.DateOnly, c.Date); e != nil || c.Key == "" || c.Asset == "" || !slices.Contains(in.Scope.Keys, c.Key) {
			return false
		}
	}
	return true
}
