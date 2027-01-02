package workbench

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"huikan/internal/calendar"
	"huikan/internal/query"
	"huikan/internal/risk"
	"huikan/internal/riskapp"
)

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
	var budget riskapp.BudgetReport
	var err error
	if r.Method == http.MethodPost {
		err = s.queries().CheckBudgetAccount(ctx, id)
	} else {
		now := quotes.Now()
		budget, err = s.valuationAt(now).Budget(ctx, id, calendar.CompletedSession(now))
	}

	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 400, "请先同步账户净值或持仓")
		return
	}
	if errors.Is(err, query.ErrCash) || errors.Is(err, riskapp.ErrSnapshot) {
		writeError(w, 500, err.Error())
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
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
			writeError(w, 400, risk.ErrFloor.Error())
			return
		}
		err = risk.SetFloor(ctx, s.db, id, input.Floor, input.Clear)
		if errors.Is(err, risk.ErrFloor) {
			writeError(w, 400, err.Error())
			return
		}

		if err != nil {
			writeError(w, 500, "保存预算失败")
			return
		}
		w.WriteHeader(204)
		return
	}
	writeJSON(w, 200, budget)
}
