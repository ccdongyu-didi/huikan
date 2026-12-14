package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

const pmccSchema = `
CREATE TABLE IF NOT EXISTS pmcc_strategies (
	id INTEGER PRIMARY KEY,
	payload TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS pmcc_strategy_legs (
	open_id TEXT PRIMARY KEY,
	strategy_id INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS pmcc_strategy_legs_by_strategy ON pmcc_strategy_legs (strategy_id);`

type pmccClose struct {
	ID          string  `json:"id"`
	Date        string  `json:"date"`
	Quantity    float64 `json:"quantity"`
	Cash        float64 `json:"cash"`
	Realized    float64 `json:"realized"`
	Kind        string  `json:"kind,omitempty"`
	Unpriced    bool    `json:"unpriced,omitempty"`
	ExecutionID string  `json:"executionId,omitempty"`
	clock       pmccClock
}

type pmccLeg struct {
	ID               string      `json:"id"`
	Account          string      `json:"account"`
	Asset            string      `json:"asset"`
	Side             string      `json:"side"`
	Date             string      `json:"date"`
	Expiration       string      `json:"expiration"`
	Strike           float64     `json:"strike"`
	Quantity         float64     `json:"quantity"`
	Multiplier       float64     `json:"multiplier"`
	Price            float64     `json:"price"`
	Fees             float64     `json:"fees"`
	OpenCash         float64     `json:"openCash"`
	Closes           []pmccClose `json:"closes"`
	contract         string
	clock            pmccClock
	settlementReview []string
}

type pmccRoll struct {
	From  string `json:"from"`
	Close string `json:"close"`
	To    string `json:"to"`
}

type pmccStrategy struct {
	ID    int64      `json:"id"`
	Name  string     `json:"name"`
	Legs  []string   `json:"legs"`
	Rolls []pmccRoll `json:"rolls"`
}

func readPMCCLegs(ctx context.Context, tx *sql.Tx, activeKey string) ([]pmccLeg, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM ibkr_trade_executions
		ORDER BY config_key = ? DESC, trade_date, account, trade_id`, activeKey)
	if err != nil {
		return nil, err
	}
	legs := make([]pmccLeg, 0)
	index := make(map[string]int)
	closes := make(map[string]pmccSettlement)
	for rows.Next() {
		var payload string
		var source ibkrExecution
		if err := rows.Scan(&payload); err != nil {
			rows.Close()
			return nil, err
		}
		if err := json.Unmarshal([]byte(payload), &source); err != nil {
			rows.Close()
			return nil, err
		}
		if source.Right != "C" {
			continue
		}
		id := ibkrCloseKey(source.Account, source.ID)
		_, openSeen := index[id]
		_, closeSeen := closes[id]
		if openSeen || closeSeen {
			continue
		}
		fill, err := parseIBKRFill(source)
		if err != nil {
			rows.Close()
			return nil, err
		}
		item := fill.item
		clock := pmccClock{item.Date, fill.at.Format("15:04:05"), fill.id}
		if source.Position != "O" {
			closes[id] = pmccSettlement{
				ID: id, Account: source.Account, Contract: source.Contract, Date: item.Date,
				Side: item.Side, Kind: pmccExecutionKind(source.Notes, item.Side),
				Quantity: item.Quantity, Clock: clock,
			}
			if closes[id].Kind != "" {
				price, _ := cashFlowNumber(source.Price)
				event := closes[id]
				event.Price, event.Fees, event.FeesKnown = &price, fill.feePerContract*item.Quantity, true
				closes[id] = event
			}
			continue
		}
		price, err := cashFlowNumber(source.Price)
		if err != nil {
			rows.Close()
			return nil, err
		}
		fees := fill.feePerContract * item.Quantity
		premium := price * item.Quantity * item.Multiplier
		if item.Side == "long" {
			premium = -premium
		}
		index[id] = len(legs)
		legs = append(legs, pmccLeg{
			ID: id, Account: source.Account, Asset: item.Asset, Side: item.Side, Date: item.Date, Expiration: item.Expiration,
			Strike: item.Strike, Quantity: item.Quantity, Multiplier: item.Multiplier, Price: price,
			Fees: fees, OpenCash: premium - fees, Closes: make([]pmccClose, 0),
			contract: source.Contract, clock: clock,
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT ibkr_open_id, ibkr_close_id, trade_date, quantity, entry, exit, multiplier, fees-fee_rebate
		FROM trades WHERE option_type='call' AND ibkr_open_id<>'' AND ibkr_close_id<>'' AND ibkr_realized IS NULL
		ORDER BY trade_date, ibkr_close_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var openID string
		var close pmccClose
		var entry, exit, multiplier, fees float64
		if err := rows.Scan(&openID, &close.ID, &close.Date, &close.Quantity, &entry, &exit, &multiplier, &fees); err != nil {
			return nil, err
		}
		i, ok := index[openID]
		if !ok {
			continue
		}
		leg := &legs[i]
		close.Kind, close.clock = closes[close.ID].Kind, closes[close.ID].Clock
		if close.Kind != "" {
			close.ExecutionID = close.clock.ID
		}
		if close.clock.Date == "" {
			close.clock.Date = close.Date
		}
		sign := 1.0
		if leg.Side == "short" {
			sign = -1
		}
		close.Realized = sign*(exit-entry)*close.Quantity*multiplier - fees
		close.Cash = sign*exit*close.Quantity*multiplier - (fees - leg.Fees*close.Quantity/leg.Quantity)
		if n := len(leg.Closes); n > 0 && leg.Closes[n-1].ID == close.ID {
			last := &leg.Closes[n-1]
			last.Quantity += close.Quantity
			last.Cash += close.Cash
			last.Realized += close.Realized
		} else {
			leg.Closes = append(leg.Closes, close)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	settlements, err := readPMCCSettlements(ctx, tx)
	if err != nil {
		return nil, err
	}
	applyPMCCSettlements(legs, closes, settlements)
	return legs, nil
}

func pmccRollClose(old, next pmccLeg, closeID string) (pmccClose, bool) {
	if old.ID == next.ID || old.Side != "short" || next.Side != "short" ||
		old.Date > next.Date || old.Multiplier != next.Multiplier ||
		(old.Strike == next.Strike && old.Expiration == next.Expiration) {
		return pmccClose{}, false
	}
	for _, close := range old.Closes {
		if close.ID == closeID && close.Kind == "" && close.Date == next.Date && math.Abs(close.Quantity-next.Quantity) < 1e-9 {
			return close, true
		}
	}
	return pmccClose{}, false
}

func validatePMCC(strategy pmccStrategy, legs []pmccLeg) error {
	if strategy.ID < 0 || strategy.Name == "" || len([]rune(strategy.Name)) > 80 || len(strategy.Legs) == 0 || len(strategy.Legs) > 1000 {
		return errors.New("请输入策略名称并至少选择一笔长期 Call 开仓")
	}
	available := make(map[string]pmccLeg, len(legs))
	for _, leg := range legs {
		available[leg.ID] = leg
	}
	selected := make(map[string]pmccLeg, len(strategy.Legs))
	var account, asset string
	var shorts []pmccLeg
	assigned := make([]pmccLeg, 0, len(strategy.Legs))
	hasLong := false
	for _, id := range strategy.Legs {
		leg, found := available[id]
		if _, duplicate := selected[id]; !found || duplicate {
			return errors.New("所选开仓记录缺失或重复，请重新选择")
		}
		if account == "" {
			account, asset = leg.Account, leg.Asset
		}
		if leg.Account != account || leg.Asset != asset {
			return errors.New("同一 PMCC 档案的各腿须属于同一账户和标的")
		}
		selected[id] = leg
		assigned = append(assigned, leg)
		if leg.Side == "long" {
			hasLong = true
		} else {
			shorts = append(shorts, leg)
		}
	}
	if !hasLong {
		return errors.New("请选择至少一笔长期 Call 开仓")
	}
	for _, short := range shorts {
		clock := short.clock
		if clock.Date == "" {
			clock.Date = short.Date
		}
		open := pmccOpenLegs(assigned, clock)
		covered := allocatePMCCCoverage(open, clock.Date, false)
		for _, leg := range open {
			if leg.Side == "short" && leg.Expiration >= clock.Date && leg.Quantity > covered[leg.ID] {
				return errors.New("短腿开仓时长腿覆盖张数不足，请核对成交时间、到期日和已占用张数")
			}
		}
	}
	usedClose, usedOpen := make(map[[2]string]bool), make(map[string]bool)
	for _, roll := range strategy.Rolls {
		old, oldOK := selected[roll.From]
		next, nextOK := selected[roll.To]
		key := [2]string{roll.From, roll.Close}
		if _, ok := pmccRollClose(old, next, roll.Close); !oldOK || !nextOK || !ok || usedClose[key] || usedOpen[roll.To] {
			return errors.New("滚仓须关联同日、同张数且未重复使用的旧短腿平仓和新短腿开仓")
		}
		usedClose[key], usedOpen[roll.To] = true, true
	}
	return nil
}

func readPMCCStrategies(ctx context.Context, tx *sql.Tx) ([]pmccStrategy, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, payload FROM pmcc_strategies ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	strategies := make([]pmccStrategy, 0)
	for rows.Next() {
		var id int64
		var payload string
		var strategy pmccStrategy
		if err := rows.Scan(&id, &payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(payload), &strategy); err != nil {
			return nil, err
		}
		strategy.ID = id
		strategies = append(strategies, strategy)
	}
	return strategies, rows.Err()
}

func (s *service) handlePMCC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodGet, http.MethodPost)
		return
	}
	var strategy pmccStrategy
	if r.Method == http.MethodPost {
		if r.Header.Get("X-PMCC") != "1" {
			writeError(w, http.StatusBadRequest, "请通过 PMCC 策略页面保存")
			return
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 192<<10))
		dec.DisallowUnknownFields()
		var extra any
		if dec.Decode(&strategy) != nil || dec.Decode(&extra) != io.EOF {
			writeError(w, http.StatusBadRequest, "策略档案格式无效")
			return
		}
		strategy.Name = strings.TrimSpace(strategy.Name)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取 PMCC 档案")
		return
	}
	defer tx.Rollback()
	legs, err := readPMCCLegs(ctx, tx, flexTradeKey(loadFlexCredentials()))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取 IBKR 开仓归档")
		return
	}
	if r.Method == http.MethodGet {
		strategies, err := readPMCCStrategies(ctx, tx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取 PMCC 档案")
			return
		}
		target := pmccTargetDate()
		snapshots, err := readPMCCPositionDays(ctx, tx, target)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取日终持仓")
			return
		}
		statuses := pmccStatuses(strategies, legs, snapshots, target)
		if err := tx.Commit(); err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取 PMCC 档案")
			return
		}
		_, syncErr := loadPMCCPositionConfig()
		issue := ""
		if syncErr != nil {
			issue = syncErr.Error()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"legs": legs, "strategies": strategies, "statuses": statuses, "targetDate": target,
			"positionSyncConfigured": syncErr == nil, "positionSyncIssue": issue,
		})
		return
	}
	if err := validatePMCC(strategy, legs); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := savePMCCStrategy(ctx, tx, &strategy); err != nil {
		if errors.Is(err, errPMCCLegOwned) {
			writeError(w, http.StatusConflict, err.Error())
		} else if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "该策略档案不存在")
		} else {
			writeError(w, http.StatusInternalServerError, "策略档案保存失败")
		}
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "策略档案保存失败")
		return
	}
	writeJSON(w, http.StatusOK, strategy)
}

var errPMCCLegOwned = errors.New("有开仓成交已归入其他策略档案")

func savePMCCStrategy(ctx context.Context, tx *sql.Tx, strategy *pmccStrategy) error {
	payload, err := json.Marshal(strategy)
	if err != nil {
		return err
	}
	if strategy.ID == 0 {
		result, err := tx.ExecContext(ctx, `INSERT INTO pmcc_strategies (payload) VALUES (?)`, string(payload))
		if err != nil {
			return err
		}
		strategy.ID, err = result.LastInsertId()
		if err != nil {
			return err
		}
	} else {
		result, err := tx.ExecContext(ctx, `UPDATE pmcc_strategies SET payload=? WHERE id=?`, string(payload), strategy.ID)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return sql.ErrNoRows
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM pmcc_strategy_legs WHERE strategy_id=?`, strategy.ID); err != nil {
			return err
		}
	}
	for _, id := range strategy.Legs {
		result, err := tx.ExecContext(ctx, `INSERT INTO pmcc_strategy_legs VALUES (?, ?) ON CONFLICT(open_id) DO NOTHING`, id, strategy.ID)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return errPMCCLegOwned
		}
	}
	return nil
}
