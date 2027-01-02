package ledger

import (
	"crypto/sha256"
	"fmt"
	"time"
)

type Lot struct {
	ID          string  `json:"-"`
	CloseID     string  `json:"-"`
	OpenDate    string  `json:"openDate,omitempty"`
	HoldingDays *int    `json:"holdingDays,omitempty"`
	OpenDTE     *int    `json:"openDTE,omitempty"`
	Asset       string  `json:"asset"`
	OptionType  string  `json:"optionType"`
	Side        string  `json:"side"`
	Date        string  `json:"closeDate"`
	Expiration  string  `json:"expiration"`
	Strike      float64 `json:"strike"`
	Entry       float64 `json:"entry,omitempty"`
	Exit        float64 `json:"exit"`
	Quantity    float64 `json:"quantity"`
	Multiplier  float64 `json:"multiplier"`
	Fees        float64 `json:"feesUSD"`
	NetPnL      float64 `json:"netPnLUSD"`
	PnLSource   string  `json:"pnlSource,omitempty"`
}

type Closing struct {
	Ref          string   `json:"ref"`
	Asset        string   `json:"asset"`
	Date         string   `json:"closeDate"`
	OptionType   string   `json:"optionType"`
	Side         string   `json:"side"`
	Strike       float64  `json:"strike"`
	Expiration   string   `json:"expiration"`
	Quantity     float64  `json:"quantity"`
	NetPnL       float64  `json:"netPnLUSD"`
	EntryPremium *float64 `json:"openPremiumPerShare,omitempty"`
	ExitPremium  *float64 `json:"closePremiumPerShare,omitempty"`
	HoldingDays  *float64 `json:"holdingDays,omitempty"`
	OpenDTE      *float64 `json:"openDTE,omitempty"`
	Lots         []Lot    `json:"-"`
}

// ClosingLot converts a persisted trade with fees already net of rebates.
func (t Trade) ClosingLot() Lot {
	item := Lot{
		ID: t.ID, CloseID: t.IBKRCloseID, OpenDate: t.OpenDate, Asset: t.Asset,
		OptionType: t.OptionType, Side: t.Side, Date: t.Date, Expiration: t.Expiration,
		Strike: t.Strike, Entry: t.Entry, Exit: t.Exit, Quantity: t.Quantity,
		Multiplier: t.Multiplier, Fees: t.Fees,
	}
	item.CalculatePnL(t.IBKRRealized)
	return item
}

// WithDates supplies timing details only to analytical consumers.
func (lot Lot) WithDates() Lot {
	if n, ok := calendarDays(lot.OpenDate, lot.Date); ok {
		lot.HoldingDays = &n
	}
	if n, ok := calendarDays(lot.OpenDate, lot.Expiration); ok {
		lot.OpenDTE = &n
	}
	return lot
}

func (lot Lot) Key() string {
	if lot.CloseID != "" {
		return "close:" + lot.CloseID
	}
	return "trade:" + lot.ID
}

func GroupClosings(lots []Lot) ([]Closing, map[string]string) {
	refs := make(map[string]string)
	indices := make(map[string]int)
	closings := make([]Closing, 0, len(lots))
	for _, lot := range lots {
		key := lot.Key()
		index, exists := indices[key]
		if !exists {
			sum := sha256.Sum256([]byte(key))
			ref := fmt.Sprintf("T%x", sum[:8])
			refs[ref] = key
			index = len(closings)
			indices[key] = index
			closings = append(closings, Closing{Ref: ref, Asset: lot.Asset, Date: lot.Date, OptionType: lot.OptionType,
				Side: lot.Side, Strike: lot.Strike, Expiration: lot.Expiration})
		}
		closing := &closings[index]
		closing.Quantity += lot.Quantity
		closing.NetPnL += lot.NetPnL
		closing.Lots = append(closing.Lots, lot.WithDates())
	}
	for i := range closings {
		closing := &closings[i]
		var entry, exit, holding, dte float64
		hasEntry, hasHolding, hasDTE := true, true, true
		for _, lot := range closing.Lots {
			entry += lot.Entry * lot.Quantity
			exit += lot.Exit * lot.Quantity
			hasEntry = hasEntry && lot.PnLSource == "" && lot.Entry > 0
			if lot.HoldingDays != nil {
				holding += float64(*lot.HoldingDays) * lot.Quantity
			} else {
				hasHolding = false
			}
			if lot.OpenDTE != nil {
				dte += float64(*lot.OpenDTE) * lot.Quantity
			} else {
				hasDTE = false
			}
		}
		if closing.Quantity <= 0 {
			continue
		}
		exit /= closing.Quantity
		closing.ExitPremium = &exit
		if hasEntry {
			entry /= closing.Quantity
			closing.EntryPremium = &entry
		}
		if hasHolding {
			holding /= closing.Quantity
			closing.HoldingDays = &holding
		}
		if hasDTE {
			dte /= closing.Quantity
			closing.OpenDTE = &dte
		}
	}
	return closings, refs
}

func calendarDays(from, to string) (int, bool) {
	start, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return 0, false
	}
	end, err := time.Parse(time.DateOnly, to)
	if err != nil || end.Before(start) {
		return 0, false
	}
	return int((end.Unix() - start.Unix()) / 86400), true
}

func (item *Lot) CalculatePnL(realized *float64) {
	item.PnLSource = ""
	premium := item.Exit - item.Entry
	if item.Side == "short" {
		premium = -premium
	}
	item.NetPnL = premium*item.Quantity*item.Multiplier - item.Fees
	if realized != nil {
		item.NetPnL = *realized
		item.PnLSource = "IBKR 已实现盈亏，开仓明细缺失"
	}
}
