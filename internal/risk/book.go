package risk

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"huikan/internal/positions"
)

var validSymbol = regexp.MustCompile(`^[A-Z0-9][A-Z0-9.-]{0,14}$`)

// Unit values exclude direction, contract count and multiplier.
type Unit struct {
	Delta float64 `json:"delta"`
	Theta float64 `json:"theta"`
	Down  float64 `json:"down"`
	Up    float64 `json:"up"`
}

type Contract struct {
	Unit *Unit `json:"unit,omitempty"`
	positions.Position
	ID      string    `json:"id"`
	Right   string    `json:"right"`
	Expiry  string    `json:"expiry"`
	Strike  float64   `json:"strike"`
	Reason  string    `json:"reason,omitempty"`
	Prices  []float64 `json:"prices,omitempty"`
	Changes []float64 `json:"changes,omitempty"`
}

type Book struct {
	Symbol    string     `json:"symbol"`
	Symbols   []string   `json:"symbols"`
	Contracts []Contract `json:"contracts"`
	Unknown   []string   `json:"unknown"`
}

func BuildBook(day positions.Snapshot, symbol string, facts map[string]*positions.ContractFacts) Book {
	book := Book{Symbol: symbol, Symbols: []string{}, Contracts: []Contract{}, Unknown: []string{}}
	bySymbol := make(map[string][]Contract)
	for id, pos := range day.Positions {
		if pos.Quantity == 0 {
			continue
		}
		f := positions.MergePosition(pos, facts[id])
		switch {
		case f.Asset == "":
			book.Unknown = append(book.Unknown, id+" · 缺少可匹配的历史成交或标的")
			continue
		case slices.Contains(f.Conflicts, "标的"):
			book.Unknown = append(book.Unknown, id+" · 持仓或历史成交冲突："+strings.Join(f.Conflicts, "、"))
			continue
		case !validSymbol.MatchString(f.Asset):
			book.Unknown = append(book.Unknown, id+" · 标的代码待核对")
			continue
		}
		c := Contract{Position: pos, ID: id, Expiry: f.Expiry, Strike: f.Strike, Right: f.Right}
		c.Symbol = f.Asset
		_, expiryErr := time.Parse(time.DateOnly, f.Expiry)
		switch {
		case len(f.Conflicts) > 0:
			c.Reason = "请核对持仓与历史成交，冲突字段：" + strings.Join(f.Conflicts, "、")
		case f.Strike <= 0 || expiryErr != nil || (f.Right != "P" && f.Right != "C") || pos.Multiplier <= 0:
			c.Reason = "合约资料不全，请补齐历史成交"
		case c.Expiry <= day.Date:
			c.Reason = "合约已到期"
		case pos.Mark == nil:
			c.Reason = "缺少日终报价"
		}
		bySymbol[f.Asset] = append(bySymbol[f.Asset], c)
	}
	for asset := range bySymbol {
		book.Symbols = append(book.Symbols, asset)
	}
	sort.Strings(book.Symbols)
	if symbol == "" && len(book.Symbols) > 0 {
		book.Symbol = book.Symbols[0]
		if bySymbol["SPY"] != nil {
			book.Symbol = "SPY"
		}
	}
	book.Contracts = append(book.Contracts, bySymbol[book.Symbol]...)
	sort.Strings(book.Unknown)
	sort.Slice(book.Contracts, func(i, j int) bool { return book.Contracts[i].ID < book.Contracts[j].ID })
	return book
}
