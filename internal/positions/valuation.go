package positions

import (
	"math"
	"slices"
	"strings"
	"time"
)

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

type ContractFacts struct {
	Asset, Right, Expiry string
	Strike, Multiplier   float64
	Conflicts            []string
}

// A series of executions describes one contract. Only the snapshot supplies exposure.
func mergeFact[T comparable](field *T, value T, name string, facts *ContractFacts) {
	var empty T
	if value == empty {
		return
	}
	if *field == empty {
		*field = value
		return
	}
	if *field != value && !slices.Contains(facts.Conflicts, name) {
		facts.Conflicts = append(facts.Conflicts, name)
	}
}

func (f *ContractFacts) MergeExecution(e ContractFacts) {
	mergeFact(&f.Asset, e.Asset, "标的", f)
	mergeFact(&f.Right, e.Right, "类型", f)
	mergeFact(&f.Expiry, e.Expiry, "到期日", f)
	mergeFact(&f.Strike, e.Strike, "行权价", f)
	mergeFact(&f.Multiplier, e.Multiplier, "乘数", f)
}

type Row struct {
	ID string `json:"id"`
	Position
	DTE    *int     `json:"dte,omitempty"`
	Net    *float64 `json:"net,omitempty"`
	PnL    *float64 `json:"pnl,omitempty"`
	Source string   `json:"source,omitempty"`
	Issue  string   `json:"issue,omitempty"`
}

func MergePosition(p Position, f *ContractFacts) *ContractFacts {
	if f == nil {
		f = &ContractFacts{}
	}
	mergeFact(&f.Asset, p.Symbol, "标的", f)
	mergeFact(&f.Right, p.PutCall, "类型", f)
	mergeFact(&f.Strike, p.Strike, "行权价", f)
	mergeFact(&f.Expiry, p.Expiry, "到期日", f)
	mergeFact(&f.Multiplier, p.Multiplier, "乘数", f)
	return f
}

func NewRow(id, date string, p Position, f *ContractFacts) Row {
	r := Row{ID: id, Position: p}
	f = MergePosition(p, f)
	var issues []string
	if len(f.Conflicts) > 0 {
		issues = append(issues, strings.Join(f.Conflicts, "、")+"冲突")
	}
	if !slices.Contains(f.Conflicts, "标的") {
		r.Symbol = f.Asset
	} else {
		r.Symbol = ""
	}
	if !slices.Contains(f.Conflicts, "类型") && (f.Right == "P" || f.Right == "C") {
		r.PutCall = f.Right
	} else {
		r.PutCall = ""
	}
	if !slices.Contains(f.Conflicts, "行权价") && f.Strike > 0 {
		r.Strike = f.Strike
	} else {
		r.Strike = 0
	}
	r.Expiry = ""
	if exp, err := time.Parse(time.DateOnly, f.Expiry); err == nil && !slices.Contains(f.Conflicts, "到期日") {
		base, _ := time.Parse(time.DateOnly, date)
		n := int(exp.Sub(base).Hours() / 24)
		r.DTE = &n
		r.Expiry = f.Expiry
		if n < 0 {
			issues = append(issues, "到期日早于报表日")
		}
	}
	if r.Symbol == "" || r.PutCall == "" || r.Strike == 0 || r.Expiry == "" {
		issues = append(issues, "合约资料待补")
	}
	units := p.Quantity * p.Multiplier
	if p.Mark == nil {
		issues = append(issues, "缺日终价")
	}
	if !slices.Contains(f.Conflicts, "乘数") && units != 0 {
		if p.Mark != nil {
			net := *p.Mark * units
			if p.Value != nil && math.Abs(net-*p.Value) > 0.01+math.Abs(units)*0.000001 {
				issues = append(issues, "张数与市值待核对")
			} else if finite(net) {
				r.Net = &net
			}
		}
		if p.Basis != nil && *p.Basis/units >= 0 {
			cost := *p.Basis / units
			if r.Cost == nil {
				r.Cost = &cost
			} else if math.Abs(*r.Cost-cost) > 0.0001+0.01/math.Abs(units) {
				r.Cost = nil
				issues = append(issues, "成本口径冲突")
			}
		}
	}
	if r.Cost == nil {
		issues = append(issues, "缺单位成本")
	}
	if p.Unrealized != nil {
		r.PnL = p.Unrealized
		r.Source = "券商"
	} else if r.Cost != nil && r.Net != nil {
		v := (*p.Mark - *r.Cost) * units
		if finite(v) {
			r.PnL = &v
			r.Source = "估算"
		}
	}
	r.Issue = strings.Join(issues, " · ")
	return r
}
