package workbench

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/httpx"
	"huikan/internal/ingestion"
	"huikan/internal/ledger"
	"huikan/internal/market"
	"huikan/internal/query"
	"huikan/internal/review"
	"huikan/internal/tradeapp"
	"huikan/internal/workspace"
)

type trade = ledger.Trade

type ratedTrade = query.RatedTrade

func (s *service) queries() query.Service { return query.New(s.db) }

type service struct {
	history    *market.History
	demo       bool
	member     bool
	db         *sql.DB
	ingestOnce sync.Once
	intake     *ingestion.Service
	now        func() time.Time
}

func pmccEnabled() bool { return os.Getenv("HUIKAN_PMCC") == "1" }

func (s *service) handleAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == tradeViewPath {
		s.tradeView(w, r)
		return
	}
	if r.URL.Path == "/api/agent" {
		s.agentAPI(w, r)
		return
	}
	if r.URL.Path == "/api/leaps/research" {
		s.handleLEAPSResearch(w, r)
		return
	}
	if r.URL.Path == "/api/market/candles" {
		serveMarketCandles(w, r, "")
		return
	}
	if r.URL.Path == "/api/market/spy" {
		serveSPYHistory(w, r)
		return
	}
	if r.URL.Path == "/api/health" {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if s.handleIngestion(w, r) {
		return
	}
	switch r.URL.Path {
	case groupsPath:
		s.reviewGroups(w, r)
		return
	case "/api/trade-chain":
		s.tradeChain(w, r)
		return
	case "/api/positions":
		s.handlePositions(w, r)
		return
	case "/api/risk/budget":
		s.handleBudget(w, r)
		return
	case "/api/risk/stress":
		s.handleAccountStress(w, r)
		return
	case "/api/risk":
		s.handleRisk(w, r)
		return
	case "/api/pmcc", "/api/pmcc/residual", "/api/pmcc/scenario":
		if !pmccEnabled() {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/pmcc":
			s.handlePMCC(w, r)
		case "/api/pmcc/residual":
			s.handlePMCCResidual(w, r)
		case "/api/pmcc/scenario":
			s.handlePMCCScenario(w, r)
		}
		return
	}
	if r.URL.Path == "/api/ibkr/drawdown/trades" {
		s.getDrawdownTradeScope(w, r)
		return
	}
	if r.URL.Path == "/api/trades" {
		switch r.Method {
		case http.MethodGet:
			s.listTrades(w, r)
		case http.MethodPost:
			s.saveTrade(w, r, "")
		default:
			methodNotAllowed(w, http.MethodGet, http.MethodPost)
		}
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/trades/") {
		writeError(w, http.StatusNotFound, "API 路径不存在")
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/api/trades/")
	if !ledger.ValidID(id) {
		writeError(w, http.StatusBadRequest, "交易记录 ID 无效")
		return
	}
	switch r.Method {
	case http.MethodPatch:
		s.patchTradeReview(w, r, id)
	case http.MethodPut:
		s.saveTrade(w, r, id)
	case http.MethodDelete:
		s.deleteTrade(w, r, id)
	default:
		methodNotAllowed(w, http.MethodPut, http.MethodPatch, http.MethodDelete)
	}
}

func (s *service) listTrades(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	var trades []ratedTrade
	var groups []*review.Group
	var err error
	grouped := r.Header.Get("X-Review-Groups") == "1"
	if grouped {
		u, _ := r.Context().Value(workspaceIdentity{}).(identity)
		if !checkReviewScope(w, r, u) {
			return
		}
		if !reviewGroupsEnabled() || s.demo || u.Admin == s.member {
			http.NotFound(w, r)
			return
		}
		if r.URL.RawQuery != "" || len(r.Header.Values("X-Review-Groups")) != 1 {
			writeError(w, 400, "分组视图需要完整交易列表")
			return
		}
		trades, groups, err = s.groupedTradeSnapshot(r.Context())
	} else {
		trades, err = s.queries().TradeList(r.Context(), query.ClosingQuery{
			From: v.Get("from"), To: v.Get("to"), Account: v.Get("account"), Asset: v.Get("asset"), Side: v.Get("side"), OptionType: v.Get("optionType"),
		})
	}
	if err != nil {
		log.Printf("list trades: %v", err)
		writeError(w, 500, "读取交易记录失败")
		return
	}
	s.preparePageRows(trades)
	if grouped {
		writeJSON(w, http.StatusOK, map[string]any{"trades": trades, "groups": groups})
		return
	}
	writeJSON(w, 200, trades)
}
func (s *service) preparePageRows(trades []ratedTrade) {
	if s.demo {
		for i := range trades {
			if trades[i].ReviewNote == nil {
				trades[i].ReviewNote = workspace.LegacyDemoNote(trades[i].Trade)
			}
		}
	}
	if !s.demo {
		for i := range trades {
			t := &trades[i]
			if t.WorkspaceKey != "" {
				t.TradeTarget = review.Target(t.WorkspaceKey, t.ID, t.ClosingKey, t.RowVersion)
			}
		}
	}
}

// A trade target is supplied separately from the editable transaction body.
// Keep legacy browser imports create-only even when two tabs migrate at once.
func tradeCondition(w http.ResponseWriter, r *http.Request) (target string, create, ok bool) {
	targets, conditions := r.Header.Values("X-Trade-Target"), r.Header.Values("If-None-Match")
	if len(targets) > 1 || len(conditions) > 1 || len(targets) == 1 && (len(conditions) > 0 || strings.Contains(targets[0], ",")) ||
		len(conditions) > 0 && (r.Method != "PUT" || conditions[0] != "*") {
		writeError(w, 400, "交易写入条件重复或不兼容")
		return
	}
	if len(conditions) == 1 {
		return "", true, true
	}
	if len(targets) == 0 || targets[0] == "" {
		writeError(w, 409, review.ErrStale.Error())
		return
	}
	return targets[0], false, true
}

func (s *service) saveTrade(w http.ResponseWriter, r *http.Request, id string) {
	var item trade
	if !decodeTrade(w, r, &item) {
		return
	}
	create := id == ""
	var target string
	if !create {
		item.ID = id
		var ok bool
		target, create, ok = tradeCondition(w, r)
		if !ok {
			return
		}
	}
	if !s.validateTrade(w, &item) {
		return
	}
	token, err := s.trading().Save(r.Context(), &item, target, create)
	if errors.Is(err, tradeapp.ErrExists) {
		code := 409
		if r.Method == http.MethodPut {
			code = 412
		}
		writeError(w, code, err.Error())
		return
	}
	if errors.Is(err, review.ErrStale) {
		writeError(w, 409, err.Error())
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 409, "请重新导入含开仓的 IBKR 报表以补全该记录")
		return
	}
	if err != nil {
		log.Printf("save trade: %v", err)
		writeError(w, 500, "保存交易记录失败")
		return
	}
	result := query.ForPage(item)
	result.TradeTarget = token
	status := 200
	if r.Method == http.MethodPost {
		status = 201
	}
	writeJSON(w, status, result)
}

func (s *service) patchTradeReview(w http.ResponseWriter, r *http.Request, id string) {
	var input review.Patch
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "请提供复盘笔记、评级或标签")
		return
	}
	change, err := input.Normalize()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	target, _, ok := tradeCondition(w, r)
	if !ok {
		return
	}
	err = s.trading().PatchReview(r.Context(), id, target, change)
	if errors.Is(err, review.ErrStale) {
		writeError(w, 409, err.Error())
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 404, "交易记录不存在")
		return
	}
	if err != nil {
		log.Printf("patch trade review: %v", err)
		writeError(w, 500, "保存交易复盘信息失败")
		return
	}
	if tags := change.Tags(); tags != nil {
		writeJSON(w, http.StatusOK, tags)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *service) deleteTrade(w http.ResponseWriter, r *http.Request, id string) {
	target, _, ok := tradeCondition(w, r)
	if !ok {
		return
	}
	err := s.trading().Delete(r.Context(), id, target)
	if errors.Is(err, review.ErrStale) {
		writeError(w, 409, err.Error())
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 404, "交易记录不存在")
		return
	}
	if err != nil {
		log.Printf("delete trade: %v", err)
		writeError(w, http.StatusInternalServerError, "删除交易记录失败")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodeTrade(w http.ResponseWriter, r *http.Request, item *trade) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(item); err != nil {
		writeError(w, http.StatusBadRequest, "请求内容不是有效的交易记录")
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "请求只能包含一条交易记录")
		return false
	}
	return true
}

func (s *service) validateTrade(w http.ResponseWriter, item *trade) bool {
	if item.IBKRRealized != nil || item.IBKRCloseID != "" || item.OpenedAt != "" || item.IBKROpenID != "" {
		writeError(w, http.StatusBadRequest, "券商已实现盈亏仅支持通过 IBKR 导入")
		return false
	}
	if err := checkTrade(item, s.currentTime()); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func methodNotAllowed(w http.ResponseWriter, allowed ...string) {
	httpx.MethodNotAllowed(w, allowed...)
}
func writeJSON(w http.ResponseWriter, status int, value any) { httpx.WriteJSON(w, status, value) }
func writeError(w http.ResponseWriter, status int, message string) {
	httpx.WriteError(w, status, message)
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func (s *service) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func checkTrade(item *trade, now time.Time) error {
	today := now.In(calendar.NewYork())
	if item.Date > today.Format(time.DateOnly) {
		return errors.New("平仓日期不能晚于美东今天 " + today.Format(time.DateOnly))
	}
	return ledger.Validate(item, today)
}

// ingest binds job state to the same workspace as the request or startup task.
func (s *service) ingest() *ingestion.Service {
	s.ingestOnce.Do(func() {
		if s.intake == nil {
			s.intake = ingestion.New(s.db)
		}
		s.intake.BeginReview = s.trading().BeginImport
	})
	return s.intake
}
