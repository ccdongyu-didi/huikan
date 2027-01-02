package workbench

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"huikan/internal/calendar"
)

type pmccResidualLeg struct {
	ID        string   `json:"id"`
	Quantity  float64  `json:"quantity"`
	Mark      *float64 `json:"mark,omitempty"`
	Total     *float64 `json:"total,omitempty"`
	Intrinsic *float64 `json:"intrinsic,omitempty"`
	TimeValue *float64 `json:"timeValue,omitempty"`
	Reason    string   `json:"reason,omitempty"`
}

type pmccResidualReport struct {
	StrategyID   int64             `json:"strategyId"`
	Date         string            `json:"date"`
	SnapshotDate string            `json:"snapshotDate"`
	Spot         *float64          `json:"spot,omitempty"`
	Source       string            `json:"source,omitempty"`
	Legs         []pmccResidualLeg `json:"legs"`
}

func pmccResidualValues(holding pmccHolding, spot *float64) pmccResidualLeg {
	result := pmccResidualLeg{ID: holding.ID, Quantity: holding.Quantity}
	if holding.Mark == nil || holding.Quantity <= 0 || holding.Multiplier <= 0 {
		result.Reason = holding.Status
		return result
	}
	total := *holding.Mark * holding.Multiplier
	if !finite(total) || total < 0 {
		result.Reason = "期权日终报价无效"
		return result
	}
	result.Mark, result.Total = holding.Mark, &total
	switch {
	case holding.Multiplier != 100:
		result.Reason = "合约交割口径待核对"
	case spot == nil:
		result.Reason = "缺少同日标的收盘价"
	default:
		intrinsic := max(*spot-holding.Strike, 0) * holding.Multiplier
		if timeValue := total - intrinsic; timeValue < -1e-8 {
			result.Reason = "期权报价低于计算的内在价值"
		} else {
			// Avoid a negative segment caused solely by floating-point rounding.
			intrinsic = min(intrinsic, total)
			timeValue = total - intrinsic
			result.Intrinsic, result.TimeValue = &intrinsic, &timeValue
		}
	}
	return result
}

func (s *service) handlePMCCResidual(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	query := r.URL.Query()
	id, err := strconv.ParseInt(query.Get("strategyId"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "请选择有效的 PMCC 策略")
		return
	}
	now := quotes.Now()
	target := calendar.CompletedSession(now)
	ctx := r.Context()
	archiveKey := s.ingest().TradeArchiveKey(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取 PMCC 残值")
		return
	}
	defer tx.Rollback()
	position, err := readPMCCScenarioPosition(ctx, tx, archiveKey, id, target)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "找不到该 PMCC 策略")
		return
	}
	if err != nil || tx.Commit() != nil {
		writeError(w, http.StatusInternalServerError, "无法读取 PMCC 残值")
		return
	}

	baseline := position.SnapshotDate
	requested := query.Get("date")
	if requested != target && (baseline == "" || requested != baseline) {
		writeError(w, http.StatusConflict, "持仓快照已更新，请刷新持仓后重试")
		return
	}
	date := baseline
	if date == "" {
		date = target
	}
	report := pmccResidualReport{StrategyID: id, Date: date, SnapshotDate: baseline, Legs: []pmccResidualLeg{}}
	if baseline != "" {
		for _, holding := range position.Holdings {
			if holding.Mark == nil {
				continue
			}
			quoteCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			price, source, quoteErr := s.pmccScenarioSpot(r.WithContext(quoteCtx), position.Asset, baseline, now)
			cancel()
			if quoteErr == nil {
				report.Spot, report.Source = &price, source
			}
			break // All holdings in a strategy share their underlying.
		}
	}
	for _, holding := range position.Holdings {
		report.Legs = append(report.Legs, pmccResidualValues(holding, report.Spot))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}
