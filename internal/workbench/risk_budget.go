package workbench

import (
	"database/sql"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type budgetWarning struct {
	Start string  `json:"start"`
	Peak  string  `json:"peak"`
	Date  string  `json:"date"`
	Loss  float64 `json:"loss"`
	Alert bool    `json:"alert"`
}

// Flows on adjusted points are cumulative. Treat each daily difference as a close-of-day flow.
func budgetDrawdown(points []ibkrAdjustedPoint, target string) *budgetWarning {
	if len(points) < 2 || points[len(points)-1].Date != target {
		return nil
	}
	peak, unit := 1., 1.
	result := budgetWarning{Start: points[0].Date, Peak: points[0].Date, Date: target}
	for i, p := range points {
		if p.NAV <= 0 || !finite(p.NAV) {
			return nil
		}
		if i == 0 {
			continue
		}
		prev := points[i-1]
		d, err := time.Parse(time.DateOnly, p.Date)
		if err != nil || prev.Date >= p.Date || prev.Date < pmccPreviousSession(d).Format(time.DateOnly) || prev.Baseline != p.Baseline {
			return nil
		}
		flow := p.Deposits - prev.Deposits - (p.Withdrawals - prev.Withdrawals)
		unit *= (p.NAV - flow) / prev.NAV
		if !finite(unit) || unit <= 0 {
			return nil
		}
		if unit >= peak {
			peak = unit
			result.Peak = p.Date
		}
	}
	result.Loss = 1 - unit/peak
	result.Alert = unit <= peak*.8
	return &result
}

var budgetAmount = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,2})?$`)

func (s *service) handleBudget(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" && r.Method != "POST" {
		methodNotAllowed(w, "GET, POST")
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	id := q.Get("account")
	if id == "" || q.Get("currency") != "USD" {
		writeError(w, 400, "请选择美元账户")
		return
	}
	var nav sql.NullFloat64
	var date sql.NullString
	var cents sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT n.nav,n.report_date,b.floor_cents FROM (SELECT ? AS account) a
 LEFT JOIN ibkr_daily_nav n ON n.account=a.account AND n.currency='USD'
 LEFT JOIN risk_budgets b ON b.account=a.account AND b.currency='USD'
 WHERE n.report_date IS NOT NULL OR EXISTS (SELECT 1 FROM pmcc_position_days WHERE account=a.account)
 ORDER BY n.report_date DESC LIMIT 1`, id).Scan(&nav, &date, &cents)
	if err == sql.ErrNoRows {
		writeError(w, 400, "请先同步账户净值或持仓")
		return
	}
	if err != nil {
		writeError(w, 500, "读取预算失败")
		return
	}
	if r.Method == "POST" {
		var input struct {
			Floor string `json:"floor"`
			Clear bool   `json:"clear"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || (input.Clear && input.Floor != "") || (!input.Clear && !budgetAmount.MatchString(input.Floor)) {
			writeError(w, 400, "请输入非负美元金额，整数最多 12 位，小数最多两位")
			return
		}
		if input.Clear {
			_, err = s.db.ExecContext(ctx, "DELETE FROM risk_budgets WHERE account=? AND currency='USD'", id)
		} else {
			dollars, fraction, _ := strings.Cut(input.Floor, ".")
			value, parseErr := strconv.ParseInt(dollars+(fraction + "00")[:2], 10, 64)
			if parseErr != nil {
				writeError(w, 400, "金额无效")
				return
			}
			_, err = s.db.ExecContext(ctx, `INSERT INTO risk_budgets VALUES (?,'USD',?) ON CONFLICT(account,currency) DO UPDATE SET floor_cents=excluded.floor_cents`, id, value)
		}
		if err != nil {
			writeError(w, 500, "保存预算失败")
			return
		}
		w.WriteHeader(204)
		return
	}
	points, err := s.readIBKRAdjustedNAV(ctx, id, "USD")
	if err != nil {
		writeError(w, 500, "读取资金记录失败")
		return
	}
	target := pmccTargetDate()
	out := map[string]any{"account": id, "target": target, "date": date.String, "warning": budgetDrawdown(points, target)}
	if cents.Valid {
		out["floor"] = cents.Int64
	}
	if nav.Valid && finite(nav.Float64) {
		out["nav"] = nav.Float64
	}
	if cents.Valid && date.String == target && nav.Valid && nav.Float64 > 0 {
		snapshot, err := s.stressSnapshot(ctx, id, "USD", target)
		if err != nil {
			writeError(w, 500, "持仓读取失败")
			return
		}
		if snapshot.Date == target && len(snapshot.Contracts) > 0 {
			snapshot.Spot, snapshot.Source, err = s.pmccScenarioSpot(r, "SPY", target)
			if err != nil {
				snapshot.Message = "缺少同日 SPY 收盘价"
			} else {
				snapshot.priceBudget()
			}
		}
		out["stress"] = snapshot
	}
	writeJSON(w, 200, out)
}

// Keep only the three fixed shocks. Changes are unrounded signed contract
// contributions, so the sizing editor can scale them without repricing.
func (a *accountStress) priceBudget() {
	target := a.Spot * .9
	start, _ := time.Parse(time.DateOnly, a.Date)
	for _, days := range []int{0, 30, 90} {
		a.Columns = append(a.Columns, stressColumn{Days: days, Date: start.AddDate(0, 0, days).Format(time.DateOnly)})
		a.Points = append(a.Points, stressPoint{Spot: target})
	}
	for i := range a.Contracts {
		c := &a.Contracts[i]
		if c.Reason != "" {
			continue
		}
		m, err := c.calibrate(a.Date, a.Spot)
		if err != nil {
			c.Reason = err.Error()
			continue
		}
		a.Covered++
		c.Changes = make([]float64, len(a.Columns))
		for j, col := range a.Columns {
			var delta float64
			if col.Days == 0 {
				delta = math.Max(-*c.Mark, m.option.Price(target, m.iv)-m.baseline)
			} else {
				delta = m.value(a.Spot, target, col.Days, "linear") - *c.Mark
			}
			change := delta * c.Quantity * c.Multiplier
			p := &a.Points[j]
			if !finite(change) || delta < -*c.Mark || !finite(p.Change+change) {
				p.Invalid = "该期限无法可靠估值"
				continue
			}
			c.Changes[j] = change
			p.Change += change
		}
	}
}
