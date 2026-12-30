package agent

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"huikan/internal/ledger"
	"huikan/internal/query"
)

// Saved with a specific answer, never reconstructed from the latest thread scope.
type ChartItem struct {
	Key, Asset, Date, Side, OptionType, Expiration string
	OpenDates                                      []string
	Strike, Quantity, PnL                          float64
}

func agentCard(m match) ChartItem {
	t := m.Trade
	item := ChartItem{Key: m.Key, Asset: t.Asset, Date: t.Date, Side: t.Side, OptionType: t.OptionType, Expiration: t.Expiration, Strike: t.Strike, Quantity: t.Quantity, PnL: t.NetPnL}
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
	Items   []ChartItem
}

func (s *storedConversation) savedCards(ctx context.Context, thread, turn int64) (savedAgentCards, string, error) {
	var raw []byte
	var question string
	var saved savedAgentCards
	err := s.db.QueryRowContext(ctx, `SELECT c.body,t.question FROM agent_turn_cards c
 JOIN agent_turns t ON c.turn=t.id JOIN agent_threads h ON t.thread=h.id
 WHERE h.owner=? AND h.id=? AND t.id=?`, s.owner, thread, turn).Scan(&raw, &question)
	if err == nil {
		err = json.Unmarshal(raw, &saved)
	}
	return saved, question, err
}

func (s *Service) OpenCard(ctx context.Context, in Input) (Reply, error) {
	saved, question, err := s.savedCards(ctx, in.Thread, in.ID)
	if err != nil || in.Position < 1 || in.Position > len(saved.Items) {
		return Reply{}, errors.New("当前会话中没有这张交易卡片")
	}
	if in.Target != "chart" && in.Target != "locate" {
		return Reply{}, errors.New("不支持该卡片操作")
	}
	card := saved.Items[in.Position-1]
	data, err := s.queries.QueryClosingLots(ctx, query.ClosingQuery{From: card.Date, To: card.Date, Asset: card.Asset, Account: saved.Account, Limit: -1})
	if err != nil {
		return Reply{}, errors.New("无法核实交易，请稍后重试")
	}
	rows, refs := ledger.GroupClosings(data.Trades)
	for _, t := range rows {
		if refs[t.Ref] != card.Key {
			continue
		}
		current := agentCard(match{Trade: t, Key: card.Key})
		if current.Side != card.Side || current.Asset != card.Asset || current.Expiration != card.Expiration || current.OptionType != card.OptionType || current.Strike != card.Strike || current.Quantity != card.Quantity || math.Abs(current.PnL-card.PnL) >= 0.005 || !slices.Equal(current.OpenDates, card.OpenDates) {
			break
		}
		items, e := s.items(ctx, true)
		if e != nil {
			return Reply{}, errors.New("无法读取图表偏好")
		}
		in.Question = question
		in.decision = newAgentDecision(items)
		return in.finish(plan{}, Reply{Action: in.Target, Keys: []string{card.Key}, Asset: t.Asset, PnL: t.NetPnL, Charts: []ChartItem{current}})
	}
	return Reply{}, errors.New("这笔交易已删除或数据已变化，请重新查询。")
}

func ValidCards(in Input) bool {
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
