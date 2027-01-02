package ledger

// Metrics always starts from complete closings. The denominator and fee
// coverage have different eligibility rules from the realized result.
type Metrics struct {
	ReviewTotals
	Quantity       float64  `json:"quantity"`
	Entry          *float64 `json:"entry"`
	Exit           *float64 `json:"exit"`
	OpeningPremium *float64 `json:"openingPremiumUSD"`
	Ratio          *float64 `json:"pnlRatio"`
	Fees           *float64 `json:"feesUSD"`
	MissingFees    int      `json:"missingFeeLotCount"`
	OpenDate       string   `json:"openDate"`
	HoldingDays    *int     `json:"holdingDays"`
	Contracts      int      `json:"contractCount"`
	Eligible       bool     `json:"eligible"`
}

func TransactionMetrics(cs []*ReviewClosing) Metrics {
	m := Metrics{ReviewTotals: ReviewAmounts(cs)}
	type contract struct {
		asset, side, right, expiry string
		strike, mult               float64
	}
	contracts := map[contract]bool{}
	var entry, exit float64
	known := true
	for _, c := range cs {
		contracts[contract{c.Asset, c.Side, c.OptionType, c.Expiration, c.Strike, c.Multiplier}] = true
		for _, t := range c.Lots {
			if m.Quantity == 0 {
				m.OpenDate = t.OpenDate
			} else if m.OpenDate != t.OpenDate {
				m.OpenDate = ""
			}
			m.Quantity += t.Quantity
			if t.ReviewNet() != nil {
				m.Eligible = true
			}
			if t.IBKRRealized != nil {
				m.MissingFees++
			} else {
				if m.Fees == nil {
					m.Fees = new(float64)
				}
				*m.Fees += t.Fees
			}
			if t.IBKRRealized != nil || t.Entry <= 0 {
				known = false
			}
			entry += t.Entry * t.Quantity
			exit += t.Exit * t.Quantity
		}
	}
	m.Contracts = len(contracts)
	if len(cs) == 0 {
		return m
	}
	if days, ok := calendarDays(m.OpenDate, cs[0].Date); ok {
		m.HoldingDays = &days
	}
	if m.Contracts == 1 && m.Quantity > 0 {
		closePrice := exit / m.Quantity
		m.Exit = &closePrice
		if known {
			price, premium := entry/m.Quantity, entry*cs[0].Multiplier
			m.Entry = &price
			m.OpeningPremium = &premium
			if m.Net != nil && premium > 0 {
				ratio := *m.Net / premium
				m.Ratio = &ratio
			}
		}
	}
	return m
}
