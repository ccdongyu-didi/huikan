package ledger

// ReviewClosing is a full closing, including any legacy lots that are ineligible
// for the statistics queries. Its key (unlike an Agent ref) survives pagination.
type ReviewClosing struct {
	Versions   map[string]int64 `json:"-"`
	Masked     map[string]bool  `json:"-"`
	Ref        string           `json:"ref"`
	Date       string           `json:"date"`
	Account    string           `json:"account"`
	Asset      string           `json:"asset"`
	OptionType string           `json:"optionType"`
	Side       string           `json:"side"`
	Strike     float64          `json:"strike"`
	Expiration string           `json:"expiration"`
	Multiplier float64          `json:"multiplier"`
	Quantity   float64          `json:"quantity"`
	NetPnL     *float64         `json:"netPnLUSD"`
	Lots       []Trade          `json:"-"`
	Conflict   bool             `json:"-"`
}

func (t Trade) ReviewNet() *float64 {
	if (t.OptionType != "call" && t.OptionType != "put") || t.Strike <= 0 || t.Expiration == "" || t.Multiplier <= 0 {
		return nil
	}
	lot := t.ClosingLot()
	if !finite(lot.NetPnL) {
		return nil
	}
	return &lot.NetPnL
}

// AppendReviewLot folds only lots of the same typed reference. A single missing
// amount invalidates the whole amount, never just the missing fraction.
func AppendReviewLot(index map[string]*ReviewClosing, t Trade, account string) {
	ref := t.ClosingLot().Key()
	c := index[ref]
	if c == nil {
		c = &ReviewClosing{Ref: ref, Date: t.Date, Account: account, Asset: t.Asset, OptionType: t.OptionType, Side: t.Side,
			Strike: t.Strike, Expiration: t.Expiration, Multiplier: t.Multiplier, NetPnL: new(float64)}
		index[ref] = c
	} else if t.Date != c.Date || account != c.Account || t.Asset != c.Asset || t.Side != c.Side ||
		t.OptionType != "" && c.OptionType != "" && t.OptionType != c.OptionType ||
		t.Expiration != "" && c.Expiration != "" && t.Expiration != c.Expiration ||
		t.Strike > 0 && c.Strike > 0 && t.Strike != c.Strike || t.Multiplier > 0 && c.Multiplier > 0 && t.Multiplier != c.Multiplier {
		c.Conflict = true
	}
	// Remember the first known value even if the lexicographically first lot
	// was incomplete. A later contradiction must not depend on ID order.
	if c.OptionType == "" {
		c.OptionType = t.OptionType
	}
	if c.Expiration == "" {
		c.Expiration = t.Expiration
	}
	if c.Strike <= 0 {
		c.Strike = t.Strike
	}
	if c.Multiplier <= 0 {
		c.Multiplier = t.Multiplier
	}
	c.Quantity += t.Quantity
	c.Lots = append(c.Lots, t)
	if v := t.ReviewNet(); v != nil && c.NetPnL != nil {
		*c.NetPnL += *v
	} else {
		c.NetPnL = nil
	}
}

type ReviewTotals struct {
	Net     *float64 `json:"netPnLUSD"`
	Known   *float64 `json:"knownNetPnLUSD"`
	Missing int      `json:"missingCount"`
}

func ReviewAmounts(closings []*ReviewClosing) ReviewTotals {
	var sum ReviewTotals
	for _, c := range closings {
		if c == nil || c.NetPnL == nil {
			sum.Missing++
			continue
		}
		if sum.Known == nil {
			sum.Known = new(float64)
		}
		*sum.Known += *c.NetPnL
	}
	if sum.Missing == 0 {
		sum.Net = sum.Known
	}
	return sum
}
