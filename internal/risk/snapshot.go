package risk

import "huikan/internal/positions"

// Snapshot combines facts from one read transaction. A missing snapshot and a
// confirmed empty portfolio have different diagnostics.
func Snapshot(target, symbol string, day positions.Snapshot, facts map[string]*positions.ContractFacts, nav *float64) Stress {
	result := Stress{Target: target, Points: []Point{}, Book: Book{Symbol: symbol, Symbols: []string{}, Contracts: []Contract{}, Unknown: []string{}}}
	if day.Date == "" {
		result.Message = "尚无日终持仓快照，请同步持仓"
		return result
	}
	result.Date = day.Date
	result.Book = BuildBook(day, symbol, facts)
	if nav != nil && finite(*nav) {
		result.NAV = nav
	}
	if len(result.Contracts) == 0 {
		result.Message = "快照中没有未平仓期权"
		if symbol != "" {
			result.Message = "快照中没有未平仓 " + symbol + " 期权"
		}
		if len(result.Unknown) > 0 {
			result.Message = "尚有合约标的待核对，请补齐历史成交"
		}
	}
	return result
}
