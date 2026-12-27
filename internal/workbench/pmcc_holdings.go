package workbench

import (
	"math"
	"sort"
	"strconv"
	"time"

	"huikan/internal/ingestion"
)

type pmccClock = ingestion.SettlementClock

func pmccClockAfter(a, b pmccClock) bool {
	if a.Date != b.Date {
		return a.Date > b.Date
	}
	if b.Time == "" || a.Time == "" {
		return false
	}
	if a.Time != b.Time {
		return a.Time > b.Time
	}
	if len(a.ID) != len(b.ID) {
		return len(a.ID) > len(b.ID)
	}
	return a.ID > b.ID
}

type pmccOpenLeg struct {
	pmccLeg
	Quantity float64
}

func pmccOpenLegs(legs []pmccLeg, through pmccClock) []pmccOpenLeg {
	open := make([]pmccOpenLeg, 0, len(legs))
	for _, leg := range legs {
		if leg.Date > through.Date || (leg.Date == through.Date && through.Time != "" && leg.clock.Time > through.Time) {
			continue
		}
		remaining := leg.Quantity
		for _, close := range leg.Closes {
			// Coverage uses the position after all executions in the same reported second.
			// A close without a timestamp only releases quantity at day end.
			if close.Date > through.Date || (close.Date == through.Date &&
				through.Time != "" && (close.clock.Time == "" || close.clock.Time > through.Time)) {
				continue
			}
			remaining -= close.Quantity
		}
		if remaining > 0 {
			open = append(open, pmccOpenLeg{leg, remaining})
		}
	}
	return open
}

func allocatePMCCCoverage(open []pmccOpenLeg, date string, dayEnded bool) map[string]float64 {
	var longs, shorts []pmccOpenLeg
	for _, leg := range open {
		if leg.Expiration < date || (dayEnded && leg.Expiration == date) || leg.Multiplier != 100 {
			continue
		}
		if leg.Side == "long" {
			longs = append(longs, leg)
		} else {
			shorts = append(shorts, leg)
		}
	}
	// Assign the earliest eligible long to the latest-expiring short first.
	sort.SliceStable(longs, func(i, j int) bool { return longs[i].Expiration < longs[j].Expiration })
	sort.SliceStable(shorts, func(i, j int) bool { return shorts[i].Expiration > shorts[j].Expiration })
	covered := make(map[string]float64, len(shorts))
	for _, short := range shorts {
		need := short.Quantity
		for i := range longs {
			long := &longs[i]
			if long.Quantity <= 0 || long.Expiration <= short.Expiration ||
				long.Account != short.Account || long.Asset != short.Asset {
				continue
			}
			assigned := min(long.Quantity, need)
			long.Quantity -= assigned
			need -= assigned
			if need == 0 {
				break
			}
		}
		covered[short.ID] = short.Quantity - need
	}
	return covered
}

type pmccHolding struct {
	ID         string   `json:"id"`
	Expiration string   `json:"expiration"`
	Strike     float64  `json:"strike"`
	Side       string   `json:"side"`
	Quantity   float64  `json:"quantity"`
	Covered    float64  `json:"covered"`
	Days       int      `json:"days"`
	UnitCost   float64  `json:"unitCost"`
	Multiplier float64  `json:"multiplier"`
	Mark       *float64 `json:"mark,omitempty"`
	Unrealized *float64 `json:"unrealized,omitempty"`
	Status     string   `json:"status"`
}

type pmccUnassignedShort struct {
	ID       string  `json:"id"`
	Quantity float64 `json:"quantity"`
}

type pmccStatus struct {
	State            string                `json:"state"`
	LatestTrade      string                `json:"latestTrade"`
	SnapshotDate     string                `json:"snapshotDate"`
	DataIssues       []string              `json:"dataIssues,omitempty"`
	LongQuantity     float64               `json:"longQuantity"`
	ShortQuantity    float64               `json:"shortQuantity"`
	Uncovered        float64               `json:"uncovered"`
	UnassignedShorts []pmccUnassignedShort `json:"unassignedShorts,omitempty"`
	LongRealized     float64               `json:"longRealized"`
	ShortRealized    float64               `json:"shortRealized"`
	ShortCash        float64               `json:"shortCash"`
	RealizedPartial  bool                  `json:"realizedPartial"`
	Unrealized       *float64              `json:"unrealized,omitempty"`
	Total            *float64              `json:"total,omitempty"`
	Holdings         []pmccHolding         `json:"holdings"`
	Review           []string              `json:"review"`
}

func pmccStatuses(strategies []pmccStrategy, legs []pmccLeg, snapshots map[string]pmccPositionDay, target string) map[int64]pmccStatus {
	byID := make(map[string]pmccLeg, len(legs))
	type contractBalance struct{ long, short float64 }
	accountBalance := make(map[[2]string]contractBalance)
	owned := make(map[string]bool)
	for _, strategy := range strategies {
		for _, id := range strategy.Legs {
			owned[id] = true
		}
	}
	unassigned := make(map[[2]string][]pmccUnassignedShort)
	for _, leg := range legs {
		byID[leg.ID] = leg
	}
	for _, leg := range pmccOpenLegs(legs, pmccClock{Date: target}) {
		key := [2]string{leg.Account, leg.contract}
		balance := accountBalance[key]
		if leg.Side == "short" {
			balance.short += leg.Quantity
			if !owned[leg.ID] && leg.Expiration > target {
				scope := [2]string{leg.Account, leg.Asset}
				unassigned[scope] = append(unassigned[scope], pmccUnassignedShort{ID: leg.ID, Quantity: leg.Quantity})
			}
		} else {
			balance.long += leg.Quantity
		}
		accountBalance[key] = balance
	}
	result := make(map[int64]pmccStatus, len(strategies))
	for _, strategy := range strategies {
		assigned := make([]pmccLeg, 0, len(strategy.Legs))
		for _, id := range strategy.Legs {
			if leg, found := byID[id]; found {
				assigned = append(assigned, leg)
			}
		}
		status := pmccStatus{Holdings: []pmccHolding{}, Review: []string{}}
		snapshot := pmccPositionDay{}
		if len(assigned) > 0 {
			scope := [2]string{assigned[0].Account, assigned[0].Asset}
			snapshot = snapshots[scope[0]]
			status.UnassignedShorts = unassigned[scope]
		}
		status.SnapshotDate = snapshot.Date
		issues := make(map[string]bool)
		addReview := func(message string) {
			if !issues[message] {
				status.Review = append(status.Review, message)
				issues[message] = true
			}
		}
		settlementIssue := false
		if len(assigned) < len(strategy.Legs) {
			status.DataIssues = append(status.DataIssues, "trades")
			addReview("有开仓归档缺失，请先核对历史成交")
			status.RealizedPartial = true
		}
		for _, leg := range assigned {
			if leg.Date > target {
				addReview("有盘中成交将在对应交易日收盘后纳入统计")
				continue
			}
			status.LatestTrade = max(status.LatestTrade, leg.Date)
			if leg.Side == "short" {
				status.ShortCash += leg.OpenCash
			}
			for _, warning := range leg.settlementReview {
				settlementIssue = true
				addReview(warning)
				status.RealizedPartial = true
			}
			closed := 0.0
			for _, close := range leg.Closes {
				if close.Date > target {
					addReview("有盘中成交将在对应交易日收盘后纳入统计")
					continue
				}
				status.LatestTrade = max(status.LatestTrade, close.Date)
				closed += close.Quantity
				if close.Unpriced {
					status.RealizedPartial = true
					if close.Kind == "exercise" || close.Kind == "assignment" {
						addReview("已记录行权或指派，请核对产生的交割头寸与成本")
					} else {
						settlementIssue = true
						addReview("结算成交缺少损益数据，请核对券商报表")
					}
					continue
				}
				if leg.Side == "long" {
					status.LongRealized += close.Realized
				} else {
					status.ShortRealized += close.Realized
					status.ShortCash += close.Cash
				}
			}
			if closed > leg.Quantity {
				status.RealizedPartial = true
				addReview("已关联平仓张数超过开仓张数，请核对成交")
			}
		}
		open := pmccOpenLegs(assigned, pmccClock{Date: target})
		covered := allocatePMCCCoverage(open, target, true)
		unrealized, allMarked, needsReconciliation := 0.0, true, status.RealizedPartial
		for _, leg := range open {
			holding := pmccHolding{
				ID: leg.ID, Side: leg.Side, Expiration: leg.Expiration, Strike: leg.Strike,
				Quantity: leg.Quantity, Covered: covered[leg.ID], Days: pmccDays(target, leg.Expiration),
				UnitCost: leg.Price, Multiplier: leg.Multiplier,
			}
			if leg.Side == "long" {
				status.LongQuantity += leg.Quantity
			} else {
				status.ShortQuantity += leg.Quantity
				if leg.Expiration > target && leg.Multiplier == 100 {
					status.Uncovered += leg.Quantity - holding.Covered
				}
			}
			if leg.Expiration <= target {
				settlementIssue = true
				holding.Status = "已到期，待结算核对"
				needsReconciliation = true
			} else if leg.Multiplier != 100 {
				holding.Status = "非标准乘数，待核对合约"
				needsReconciliation = true
			} else if len(leg.settlementReview) > 0 {
				holding.Status = "结算张数待核对"
			} else {
				balance := accountBalance[[2]string{leg.Account, leg.contract}]
				if balance.long > 0 && balance.short > 0 {
					holding.Status = "持仓张数不一致"
				} else {
					holding.Status = reconcilePMCCHolding(&holding, leg, snapshot, target, balance.long-balance.short)
				}
			}
			if holding.Status == "持仓张数不一致" {
				needsReconciliation = true
			}
			if holding.Unrealized == nil {
				allMarked = false
				addReview(holding.Status)
			} else {
				unrealized += *holding.Unrealized
			}
			status.Holdings = append(status.Holdings, holding)
		}
		if len(open) > 0 && snapshot.Date != target {
			status.DataIssues = append(status.DataIssues, "snapshot")
		}
		if settlementIssue {
			status.DataIssues = append(status.DataIssues, "settlement")
		}
		if status.Uncovered > 0 {
			addReview("有 " + strconv.FormatFloat(status.Uncovered, 'f', -1, 64) + " 张短腿未找到足量的更远到期长腿")
		}
		sort.SliceStable(status.Holdings, func(i, j int) bool { return status.Holdings[i].Expiration < status.Holdings[j].Expiration })
		switch {
		case needsReconciliation || (len(open) == 0 && status.LatestTrade == ""):
			status.State = "待核对"
		case status.ShortQuantity > 0 && status.LongQuantity > 0:
			status.State = "双腿在持"
		case status.ShortQuantity > 0:
			status.State = "仅短腿在持"
		case status.LongQuantity > 0:
			status.State = "仅长腿在持"
		default:
			status.State = "已结束"
		}
		if allMarked && !needsReconciliation && status.LatestTrade != "" {
			status.Unrealized = &unrealized
			total := unrealized + status.LongRealized + status.ShortRealized
			status.Total = &total
		}
		result[strategy.ID] = status
	}
	return result
}

// The PMCC workbench can display an older snapshot with that day's fills and
// marks. Risk reports continue to use pmccStatuses at their requested target.
func pmccWorkbenchStatuses(strategies []pmccStrategy, legs []pmccLeg, snapshots map[string]pmccPositionDay, target string) map[int64]pmccStatus {
	statuses := pmccStatuses(strategies, legs, snapshots, target)
	byDate := make(map[string][]pmccStrategy)
	for _, strategy := range strategies {
		date := statuses[strategy.ID].SnapshotDate
		if date != "" && date < target {
			byDate[date] = append(byDate[date], strategy)
		}
	}
	for date, group := range byDate {
		for id, historical := range pmccStatuses(group, legs, snapshots, date) {
			current := statuses[id]
			historical.DataIssues = append(historical.DataIssues, "snapshot")
			historical.LatestTrade = current.LatestTrade
			historical.UnassignedShorts = current.UnassignedShorts
			statuses[id] = historical
		}
	}
	return statuses
}

func pmccDays(from, to string) int {
	start, errStart := time.Parse(time.DateOnly, from)
	end, errEnd := time.Parse(time.DateOnly, to)
	if errStart != nil || errEnd != nil {
		return 0
	}
	return int(end.Sub(start) / (24 * time.Hour))
}

func reconcilePMCCHolding(holding *pmccHolding, leg pmccOpenLeg, snapshot pmccPositionDay, target string, balance float64) string {
	if snapshot.Date == "" {
		return "缺少日终持仓快照"
	}
	if snapshot.Date != target {
		return "日终持仓快照待更新"
	}
	position, found := snapshot.Positions[leg.contract]
	if !found || position.Quantity != balance || position.Multiplier != leg.Multiplier ||
		(position.Quantity > 0) != (leg.Side == "long") || leg.Quantity > math.Abs(position.Quantity) {
		return "持仓张数不一致"
	}
	if position.Mark == nil {
		return "该合约缺少日终报价"
	}
	holding.Mark = position.Mark
	priceChange := *position.Mark - leg.Price
	if leg.Side == "short" {
		priceChange = -priceChange
	}
	pnl := (priceChange*leg.Multiplier - leg.Fees/leg.pmccLeg.Quantity) * leg.Quantity
	holding.Unrealized = &pnl
	return "已与券商持仓核对"
}
