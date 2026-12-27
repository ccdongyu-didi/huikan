package ledger

import (
	"crypto/sha256"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Execution is a validated fill. Matching is scoped to the account and contract.
// Price and Realized retain broker text to distinguish missing values from zero.
type Execution struct {
	Account, ID, Position, Action, Price, Realized string
	Contract                                       string
	At                                             time.Time
	Trade                                          Trade
	FeePerContract                                 float64
	Settlement                                     bool
}

// The persisted fingerprint includes only the original trade fields.
type Match struct {
	Trade
	CloseID string `json:"-"`
	Account string `json:"-"`
}
type Pending struct {
	TradeID  string  `json:"tradeId"`
	Asset    string  `json:"asset"`
	Date     string  `json:"date"`
	Quantity float64 `json:"quantity"`
}

func CloseKey(account, executionID string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(account+"\x00"+executionID)))
}

func sortExecutions(fills []Execution) {
	sort.Slice(fills, func(i, j int) bool {
		a, b := fills[i], fills[j]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		// Trade IDs are normally decimal; compare by length before lexicographic order.
		if len(a.ID) != len(b.ID) {
			return len(a.ID) < len(b.ID)
		}
		return a.ID < b.ID
	})
}

func MatchFIFO(fills []Execution, today time.Time) ([]Match, float64, []Pending, error) {
	sortExecutions(fills)
	type lot struct {
		fill      Execution
		remaining float64
	}
	type positionKey struct {
		account, contract string
		side              string
	}
	positions := make(map[positionKey][]lot)
	var items []Match
	pending := make([]Pending, 0)
	var openContracts float64
	for _, fill := range fills {
		key := positionKey{fill.Account, fill.Contract, fill.Trade.Side}
		remaining := fill.Trade.Quantity
		if fill.Position == "O" {
			positions[key] = append(positions[key], lot{fill, remaining})
			openContracts += remaining
			continue
		}
		queue := positions[key]
		var reversingOpen float64
		if fill.Position == "C;O" {
			var closingQuantity float64
			for _, open := range queue {
				closingQuantity += open.remaining
			}
			if closingQuantity <= 0 || closingQuantity >= remaining {
				// The execution contains both legs, but the report does not split their quantities.
				pending = append(pending, Pending{fill.ID, fill.Trade.Asset, fill.Trade.Date, fill.Trade.Quantity})
				delete(positions, key)
				openContracts -= closingQuantity
				continue
			}
			reversingOpen = remaining - closingQuantity
			remaining = closingQuantity
			fill.Trade.Quantity = closingQuantity
		}
		start := len(items)
		closeID := CloseKey(fill.Account, fill.ID)
		for remaining > 0 && len(queue) > 0 {
			open := &queue[0]
			if open.fill.Trade.Multiplier != fill.Trade.Multiplier || open.fill.Trade.Strike != fill.Trade.Strike ||
				open.fill.Trade.Expiration != fill.Trade.Expiration || open.fill.Trade.OptionType != fill.Trade.OptionType {
				return nil, 0, nil, fmt.Errorf("平仓成交 %s 的合约信息与开仓不一致", fill.ID)
			}
			matched := math.Min(remaining, open.remaining)
			if !fill.Settlement {
				item := fill.Trade
				hash := sha256.Sum256([]byte(strings.Join([]string{fill.Account, open.fill.ID, fill.ID}, "\x00")))
				item.ID = fmt.Sprintf("ibkr-%x", hash)
				item.OpenDate = open.fill.Trade.Date
				openHash := sha256.Sum256([]byte(open.fill.Account + "\x00" + open.fill.ID))
				item.IBKROpenID = fmt.Sprintf("%x", openHash)
				item.OpenedAt = open.fill.At.Format("2006-01-02T15:04:05")
				item.Entry, _ = strconv.ParseFloat(open.fill.Price, 64)
				item.Exit, _ = strconv.ParseFloat(fill.Price, 64)
				item.Quantity = matched
				item.Fees = (open.fill.FeePerContract + fill.FeePerContract) * matched
				item.Note = "IBKR 导入"
				if err := Validate(&item, today); err != nil {
					return nil, 0, nil, fmt.Errorf("平仓成交 %s：%w", fill.ID, err)
				}
				items = append(items, Match{Trade: item, CloseID: closeID, Account: fill.Account})
			}
			open.remaining -= matched
			remaining -= matched
			openContracts -= matched
			if open.remaining == 0 {
				queue = queue[1:]
			}
		}
		positions[key] = queue
		if reversingOpen > 0 {
			// Remaining contracts open a new position on the other side at the same price.
			fill.Trade.Side = "long"
			if fill.Action == "SELL" {
				fill.Trade.Side = "short"
			}
			openKey := positionKey{fill.Account, fill.Contract, fill.Trade.Side}
			positions[openKey] = append(positions[openKey], lot{fill, reversingOpen})
			openContracts += reversingOpen
		}
		if fill.Settlement || remaining > 0 {
			// The broker P/L applies to the whole close; for exercise/assignment it may
			// transfer the option premium into the underlying rather than realizing it here.
			items = items[:start]
			pnl, err := strconv.ParseFloat(fill.Realized, 64)
			if err != nil || !finite(pnl) {
				pending = append(pending, Pending{fill.ID, fill.Trade.Asset, fill.Trade.Date, fill.Trade.Quantity})
				continue
			}
			item := fill.Trade
			item.ID = "ibkr-realized-" + closeID
			item.Exit, _ = strconv.ParseFloat(fill.Price, 64)
			item.IBKRRealized = &pnl
			item.Note = "IBKR 已实现盈亏 · 缺开仓明细"
			if fill.Settlement {
				item.Note = "IBKR 已实现盈亏 · 行权或指派"
			}
			if err := Validate(&item, today); err != nil {
				return nil, 0, nil, fmt.Errorf("平仓成交 %s：%w", fill.ID, err)
			}
			items = append(items, Match{Trade: item, CloseID: closeID, Account: fill.Account})
		}
	}
	return items, openContracts, pending, nil
}
