package agent

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"
)

// Saved with a specific answer, never reconstructed from the latest thread scope.
type ChartItem struct {
	Stamp                                          string
	Assets                                         []string
	Partial, Unknown, Mixed                        bool
	Key, Asset, Date, Side, OptionType, Expiration string
	OpenDates                                      []string
	Strike, Quantity, PnL                          float64
}

func agentCard(m match) ChartItem {
	t := m.Trade
	item := ChartItem{Key: m.Key, Stamp: t.Stamp, Assets: t.Assets, Partial: t.Partial, Mixed: t.Mixed, Unknown: t.Unknown, Asset: t.Asset, Date: t.Date, Side: t.Side, OptionType: t.OptionType, Expiration: t.Expiration, Strike: t.Strike, Quantity: t.Quantity, PnL: t.NetPnL}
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
	Version      int
	Scope        *Scope
	Transactions []ChartItem
	Account      string      `json:",omitempty"`
	Items        []ChartItem `json:",omitempty"`
}

func savedCardsFor(in Input) savedAgentCards {
	return savedAgentCards{Version: 2, Scope: in.Scope, Transactions: in.Charts}
}
func (c savedAgentCards) rows() []ChartItem {
	if c.Version == 2 && c.Scope != nil {
		return c.Transactions
	}
	if c.Version == 0 {
		return c.Items
	}
	return nil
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
	if err != nil || in.Position < 1 || in.Position > len(saved.rows()) {
		return Reply{}, errors.New("当前会话中没有这张交易卡片")
	}
	if in.Target != "chart" && in.Target != "locate" {
		return Reply{}, errors.New("不支持该卡片操作")
	}
	card := saved.rows()[in.Position-1]
	original := saved.Version == 0
	scope := Scope{From: card.Date, To: card.Date, Asset: card.Asset, Account: saved.Account}
	if !original {
		if !ValidCards(Input{Scope: saved.Scope, Charts: saved.Transactions}) {
			return Reply{}, ErrCards
		}
		scope = *saved.Scope
	} else if card.Stamp != "" || card.Quantity <= 0 || card.Strike <= 0 || card.Expiration == "" || card.Side == "" || card.OptionType == "" || card.Asset == "" {
		return Reply{}, errors.New("旧卡片信息不足，请重新查询")
	}
	rows, err := s.transactions(ctx, scope, original)
	if err != nil {
		return Reply{}, errors.New("无法核实交易，请稍后重试")
	}
	for _, t := range rows {
		if t.Key != card.Key {
			continue
		}
		current := agentCard(match{Trade: t, Key: card.Key})
		if !original && (current.Stamp != card.Stamp || current.Partial != card.Partial || current.Mixed != card.Mixed || !slices.Equal(current.Assets, card.Assets)) || current.Unknown != card.Unknown || current.Date != card.Date || current.Side != card.Side || current.Asset != card.Asset || current.Expiration != card.Expiration || current.OptionType != card.OptionType || current.Strike != card.Strike || current.Quantity != card.Quantity || math.Abs(current.PnL-card.PnL) >= 0.005 || !slices.Equal(current.OpenDates, card.OpenDates) {
			break
		}
		items, e := s.items(ctx, true)
		if e != nil {
			return Reply{}, errors.New("无法读取图表偏好")
		}
		in.Question = question
		in.decision = newAgentDecision(items)
		return in.finish(plan{}, Reply{Original: original, Scope: &scope, Action: in.Target, Keys: []string{card.Key}, Asset: t.Asset, PnL: t.NetPnL, Charts: []ChartItem{current}})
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
	prev := -1
	for _, c := range in.Charts {
		i := slices.Index(in.Scope.Keys, c.Key)
		if i <= prev || len(in.Scope.Stamps) != len(in.Scope.Keys) || c.Stamp == "" || c.Stamp != in.Scope.Stamps[i] {
			return false
		}
		prev = i
		if _, e := time.Parse(time.DateOnly, c.Date); e != nil || c.Key == "" || c.Asset == "" {
			return false
		}
	}
	return true
}
