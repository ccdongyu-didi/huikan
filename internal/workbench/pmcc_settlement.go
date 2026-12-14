package workbench

import (
	"sort"
	"strings"
)

func pmccExecutionKind(notes, side string) string {
	for _, code := range strings.Split(notes, ";") {
		switch strings.TrimSpace(code) {
		case "A", "AEx", "Ex", "GEA":
			if side == "short" {
				return "assignment"
			}
			return "exercise"
		}
	}
	for _, code := range strings.Split(notes, ";") {
		if strings.TrimSpace(code) == "Ep" {
			return "expiration"
		}
	}
	return ""
}

func applyPMCCSettlements(legs []pmccLeg, archived map[string]pmccSettlement, imported []pmccSettlement) {
	type group struct {
		account, contract, date, kind string
	}
	groupKey := func(event pmccSettlement) group { return group{event.Account, event.Contract, event.Date, event.Kind} }
	groups := make(map[group][]pmccSettlement)
	for _, event := range archived {
		if event.Kind != "" {
			groups[groupKey(event)] = append(groups[groupKey(event)], event)
		}
	}
	xmlGroups := make(map[group][]pmccSettlement)
	for _, event := range imported {
		xmlGroups[groupKey(event)] = append(xmlGroups[groupKey(event)], event)
	}

	index := make(map[[2]string][]int)
	closeQuantities := make(map[string]float64)
	for i, leg := range legs {
		key := [2]string{leg.Account, leg.contract}
		index[key] = append(index[key], i)
	}
	var events []pmccSettlement
	for key, xmlEvents := range xmlGroups {
		archive := groups[key]
		matches, claimed := 0, make(map[string]bool)
		var extra []pmccSettlement
		for _, xmlEvent := range xmlEvents {
			found := false
			for _, existing := range archive {
				if !claimed[existing.ID] && (xmlEvent.ID == existing.ID ||
					(xmlEvent.Quantity == existing.Quantity && (xmlEvent.Side == "" || xmlEvent.Side == existing.Side))) {
					claimed[existing.ID], found = true, true
					matches++
					break
				}
			}
			if !found {
				extra = append(extra, xmlEvent)
			}
		}
		// One statement can repeat or aggregate the settlement rows already present
		// in Trades. Only accept extra rows if the overlap is individually accounted for.
		if len(extra) > 0 && matches < len(archive) {
			for _, i := range index[[2]string{key.account, key.contract}] {
				if legs[i].Date <= key.date && legs[i].Expiration >= key.date {
					legs[i].settlementReview = append(legs[i].settlementReview, "两份 IBKR 报表的结算张数无法一一对应，请核对")
				}
			}
			continue
		}
		groups[key] = append(archive, extra...)
	}
	for _, batch := range groups {
		events = append(events, batch...)
	}
	sort.Slice(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		if a.Clock.Time != b.Clock.Time {
			return a.Clock.Time != "" && (b.Clock.Time == "" || a.Clock.Time < b.Clock.Time)
		}
		return a.Clock.ID < b.Clock.ID
	})

	byID := make(map[string]pmccSettlement, len(events))
	for _, event := range events {
		byID[event.ID] = event
	}
	for i := range legs {
		for j := range legs[i].Closes {
			close := &legs[i].Closes[j]
			closeQuantities[close.ID] += close.Quantity
			event, exists := byID[close.ID]
			if exists && event.Contract == legs[i].contract && event.Account == legs[i].Account {
				close.Kind, close.ExecutionID = event.Kind, event.Clock.ID
				close.Unpriced = event.Kind != "expiration"
			}
		}
	}

	for _, event := range events {
		need := event.Quantity - closeQuantities[event.ID]
		if need <= 0 {
			continue
		}
		type allocation struct {
			i        int
			quantity float64
			final    float64
		}
		var candidates []allocation
		sides := make(map[string]bool)
		for _, i := range index[[2]string{event.Account, event.Contract}] {
			leg := legs[i]
			if leg.Date > event.Date || leg.Expiration < event.Date ||
				(event.Side != "" && event.Side != leg.Side) || pmccClockAfter(leg.clock, event.Clock) {
				continue
			}
			remaining, final := leg.Quantity, leg.Quantity
			for _, close := range leg.Closes {
				final -= close.Quantity
				if close.Date <= event.Date && !pmccClockAfter(close.clock, event.Clock) {
					remaining -= close.Quantity
				}
			}
			if remaining > 0 {
				sides[leg.Side] = true
				candidates = append(candidates, allocation{i, remaining, final})
			}
		}
		// The options report can have no expiration side. Only allocate when the
		// remaining lots agree on the side and can account for every contract.
		supply := 0.0
		for _, candidate := range candidates {
			supply += candidate.quantity
		}
		if supply < need || len(sides) != 1 {
			for _, candidate := range candidates {
				leg := &legs[candidate.i]
				leg.settlementReview = append(leg.settlementReview, "券商结算与归档开仓张数无法配对，请核对")
			}
			continue
		}
		sort.SliceStable(candidates, func(i, j int) bool {
			return pmccClockAfter(legs[candidates[j].i].clock, legs[candidates[i].i].clock)
		})
		pending := need
		conflict := false
		for _, candidate := range candidates {
			matched := min(pending, candidate.quantity)
			if matched > candidate.final {
				conflict = true
				break
			}
			pending -= matched
			if pending == 0 {
				break
			}
		}
		if conflict {
			for _, candidate := range candidates {
				leg := &legs[candidate.i]
				leg.settlementReview = append(leg.settlementReview, "结算记录与随后平仓存在重叠，请核对")
			}
			continue
		}
		for _, candidate := range candidates {
			leg := &legs[candidate.i]
			matched := min(need, candidate.quantity)
			close := pmccClose{ID: event.ID, Date: event.Date, Quantity: matched, Kind: event.Kind, ExecutionID: event.Clock.ID, clock: event.Clock}
			close.Unpriced = event.Kind != "expiration" || event.Price == nil || !event.FeesKnown
			if !close.Unpriced {
				sign := 1.0
				if leg.Side == "short" {
					sign = -1
				}
				fee := event.Fees * matched / event.Quantity
				close.Cash = sign**event.Price*matched*leg.Multiplier - fee
				close.Realized = close.Cash - sign*leg.Price*matched*leg.Multiplier - leg.Fees*matched/leg.Quantity
			}
			leg.Closes = append(leg.Closes, close)
			need -= matched
			if need == 0 {
				break
			}
		}
	}
}
