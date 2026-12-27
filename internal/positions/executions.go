package positions

import (
	"strconv"
	"strings"
	"time"
)

// Execution contains only the archived fields needed to identify an option.
type Execution struct{ Account, Category, Currency, Contract, Underlying, Right, Expiry, Strike, Multiplier string }

func MergeExecution(facts map[string]*ContractFacts, day Snapshot, fill Execution) {
	if fill.Account != day.Account || fill.Category != "OPT" || fill.Currency != "USD" || day.Positions[fill.Contract].Quantity == 0 {
		return
	}
	f := facts[fill.Contract]
	if f == nil {
		f = &ContractFacts{}
		facts[fill.Contract] = f
	}
	fact := ContractFacts{Asset: strings.ToUpper(strings.TrimSpace(fill.Underlying)), Right: strings.ToUpper(strings.TrimSpace(fill.Right))}
	if expiry, err := time.Parse("20060102", fill.Expiry); err == nil {
		fact.Expiry = expiry.Format(time.DateOnly)
	}
	if strike, err := strconv.ParseFloat(fill.Strike, 64); err == nil && finite(strike) {
		fact.Strike = strike
	}
	if multiplier, err := strconv.ParseFloat(fill.Multiplier, 64); err == nil && finite(multiplier) {
		fact.Multiplier = multiplier
	}
	f.MergeExecution(fact)
}
