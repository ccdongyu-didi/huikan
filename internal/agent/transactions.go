package agent

import (
	"context"
	"errors"
	"fmt"
	"huikan/internal/ledger"
)

// Transactions only contains information needed for analysis. Private evidence
// stays local. A model sees the allowlisted fields of a separate tool result.
type TradeReader func(context.Context, Scope, bool) ([]Transaction, error)
type Transaction struct {
	ledger.Closing
	Key, Stamp              string
	Assets                  []string
	Partial, Unknown, Mixed bool
	ByAsset, BySide         map[string]float64
}

func (s *Service) transactions(ctx context.Context, scope Scope, original bool) ([]Transaction, error) {
	if s.options.Transactions == nil {
		return nil, errors.New("未配置工作空间交易查询")
	}
	return s.options.Transactions(ctx, scope, original)
}
func (t Transaction) amount() string {
	if t.Unknown {
		return "盈亏未知"
	}
	return fmt.Sprintf("%.2f USD", t.NetPnL)
}
func (t Transaction) description() string {
	name := t.Asset
	if t.Partial {
		name += " · 仅范围内"
	}
	if t.Mixed {
		return name + " · 多合约"
	}
	return fmt.Sprintf("%s %s %s %.2f %s", name, t.Side, t.OptionType, t.Strike, t.Expiration)
}

type toolResult struct {
	ledger.Closing
	Strike  *float64 `json:"strike,omitempty"`
	Net     *float64 `json:"netPnLUSD"`
	Partial bool     `json:"partial,omitempty"`
}

func (t Transaction) public() toolResult {
	v := toolResult{Closing: t.Closing, Partial: t.Partial}
	if !t.Mixed && t.Key != "" {
		v.Strike = &t.Strike
	}
	if !t.Unknown {
		v.Net = &t.NetPnL
	}
	return v
}

func (r *Reply) record(t Transaction) {
	r.Evidence = append(r.Evidence, t.Stamp)
	if t.Unknown {
		r.Missing++
	} else {
		r.PnL += t.NetPnL
	}
}
