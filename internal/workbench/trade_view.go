package workbench

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/query"
	"huikan/internal/review"
	"huikan/internal/tradeapp"
)

const tradeViewPath = "/api/trade-view"

type tradeSnapshot struct {
	*tradeapp.Book
	token string
	rows  map[string]ratedTrade
	draw  query.DrawdownTradeScope
}

// The optional account evidence belongs to the same read as the ledger.
// Both API generations share the read transaction. Projection, rendering and
// model calls run after releasing the connection.
func (s *service) tradeFacts(ctx context.Context, enabled bool, draw *tradeapp.Filter) ([]ratedTrade, []*review.Group, query.DrawdownTradeScope, error) {
	var d query.DrawdownTradeScope
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, nil, d, err
	}
	defer tx.Rollback()
	if enabled {
		if err = review.Ready(ctx, tx); err != nil {
			return nil, nil, d, err
		}
	}
	rows, err := query.TradeListTx(ctx, tx)
	if err != nil {
		return nil, nil, d, err
	}
	var groups []*review.Group
	if enabled {
		groups, err = review.ActiveGroups(ctx, tx)
		if err != nil {
			return nil, nil, d, err
		}
	}
	if draw != nil {
		d, err = query.DrawdownTrades(ctx, tx, draw.Account, draw.From, draw.To)
		if err != nil {
			return nil, nil, d, err
		}
		d.Covered, err = ingestion.CoversTrades(ctx, tx, draw.Account, calendar.Range{From: draw.From, To: draw.To})
		if err != nil {
			return nil, nil, d, err
		}
	}
	return rows, groups, d, tx.Commit()
}

func (s *service) readBook(ctx context.Context, draw *tradeapp.Filter) (*tradeSnapshot, error) {
	enabled := !s.demo && reviewGroupsEnabled()
	rows, groups, d, err := s.tradeFacts(ctx, enabled, draw)
	if err != nil {
		return nil, err
	}
	state := &tradeSnapshot{draw: d, rows: make(map[string]ratedTrade, len(rows))}
	s.preparePageRows(rows)
	facts := make([]tradeapp.Fact, len(rows))
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err = enc.Encode([]any{enabled, s.demo, groups, rows}); err != nil {
		return nil, err
	}
	for i, t := range rows {
		facts[i] = tradeapp.Fact{Trade: t.Trade, Account: t.Account, Rating: t.Rating, Version: t.RowVersion}
		state.rows[t.ID] = t
		if err = enc.Encode(t.Account); err != nil {
			return nil, err
		}
	}
	state.token = hex.EncodeToString(h.Sum(nil))
	state.Book, err = tradeapp.NewBook(facts, groups)
	return state, err
}

type tradePage struct {
	Version      int                             `json:"schemaVersion"`
	Snapshot     string                          `json:"snapshot"`
	Transactions []*tradeapp.Transaction         `json:"transactions"`
	Closings     []*tradeapp.Closing             `json:"closings"`
	Lots         []ratedTrade                    `json:"lots"`
	Summary      tradeapp.Statistics             `json:"summary"`
	Overview     *tradeapp.Statistics            `json:"overview,omitempty"`
	Calendar     map[string]*tradeapp.Statistics `json:"calendar"`
	Drawdown     *tradeapp.Drawdown              `json:"drawdown,omitempty"`
}

func (b *tradeSnapshot) page(rows []*tradeapp.Transaction, full bool) tradePage {
	v := tradePage{Version: 1, Snapshot: b.token, Transactions: rows, Closings: []*tradeapp.Closing{}, Lots: []ratedTrade{}, Summary: tradeapp.Stats(rows)}
	for _, u := range rows {
		for _, ref := range u.ClosingRefs {
			c := b.Closings[ref]
			v.Closings = append(v.Closings, c)
			for _, id := range c.LotIDs {
				r := b.rows[id]
				if u.Partial {
					r.TradeTarget = ""
				}
				v.Lots = append(v.Lots, r)
			}
		}
	}
	if full {
		stats := tradeapp.Stats(b.Select(tradeapp.Filter{OptionsOnly: true}))
		for _, c := range b.Closings {
			if !c.Values.Eligible {
				stats.Legacy++
			}
		}
		v.Overview = &stats
		v.Calendar = tradeapp.Calendar(rows)
		if v.Calendar == nil {
			v.Calendar = map[string]*tradeapp.Statistics{}
		}
	}
	return v
}
func checkViewRequest(w http.ResponseWriter, r *http.Request, u identity) bool {
	if u.ID == 0 && !u.Guest {
		writeError(w, 401, "请重新登录")
		return false
	}
	if !u.Available || len(r.Header.Values("X-Workspace")) != 1 || r.Header.Get("X-Workspace") == "" {
		writeError(w, 403, "请从当前工作台访问")
		return false
	}
	if r.Header.Get("X-Workspace") != u.Scope() {
		w.Header().Set("X-Workspace-Changed", "1")
		writeError(w, 409, "工作台已切换，请刷新")
		return false
	}
	if r.Method == http.MethodGet {
		return true
	}
	if u.Demo || u.Guest {
		writeError(w, 403, "模拟空间仅支持查看")
		return false
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "GET", "POST")
		return false
	}
	origin, e := url.Parse(r.Header.Get("Origin"))
	if len(r.Header.Values("Origin")) != 1 || e != nil || !strings.EqualFold(origin.Host, r.Host) || origin.Scheme != "http" && origin.Scheme != "https" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		writeError(w, 403, "请求来源不匹配")
		return false
	}
	return true
}

type viewRequest struct {
	Mode  string   `json:"mode"`
	Refs  []string `json:"closingRefs"`
	Proof string   `json:"proof"`
}

func parseView(w http.ResponseWriter, r *http.Request) (url.Values, tradeapp.Filter, viewRequest, error) {
	var in viewRequest
	q, err := url.ParseQuery(r.URL.RawQuery)
	f := tradeapp.Filter{From: q.Get("from"), To: q.Get("to"), Account: q.Get("account"), Asset: q.Get("asset"), Side: q.Get("side"), OptionType: q.Get("optionType"), Result: q.Get("result")}
	invalid := tradeapp.Invalid("交易范围或参数无效")
	if err != nil {
		return nil, f, in, invalid
	}
	for name, values := range q {
		if len(values) != 1 || values[0] == "" || name != "omit" && len(values[0]) > 764 {
			return nil, f, in, invalid
		}
		switch name {
		case "from", "to", "closeFrom", "closeTo":
			if _, e := time.Parse(time.DateOnly, values[0]); e != nil {
				return nil, f, in, invalid
			}
			if strings.HasPrefix(name, "close") && q.Get("part") != "chart" {
				return nil, f, in, invalid
			}
		case "part":
			if values[0] != "chart" && values[0] != "drawdown" {
				return nil, f, in, invalid
			}
		case "symbol", "position", "focus", "omit":
			if q.Get("part") != "chart" {
				return nil, f, in, invalid
			}
		case "account", "asset", "side", "optionType", "result":
		default:
			return nil, f, in, invalid
		}
	}
	valid := func(s string, vs ...string) bool { return s == "" || slices.Contains(vs, s) }
	if !valid(f.Side, "long", "short") || !valid(f.OptionType, "call", "put") || !valid(f.Result, "win", "loss", "flat") || !valid(q.Get("position"), "all", "long", "short") || f.To != "" && f.From > f.To || q.Get("closeTo") != "" && q.Get("closeFrom") > q.Get("closeTo") {
		return nil, f, in, invalid
	}
	if q.Get("part") == "drawdown" && (f.Account == "" || f.From == "" || f.To == "") {
		return nil, f, in, invalid
	}
	if q.Get("part") == "chart" {
		if q.Get("symbol") == "" {
			return nil, f, in, invalid
		}
		f.From, f.To = q.Get("closeFrom"), q.Get("closeTo")
	}
	if r.Method == http.MethodPost {
		mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mt != "application/json" {
			return nil, f, in, invalid
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err = dec.Decode(&in); err != nil {
			return nil, f, in, err
		}
		if err = dec.Decode(new(any)); err != io.EOF {
			if err == nil {
				err = invalid
			}
			return nil, f, in, err
		}
		switch in.Mode {
		case "subset":
			if in.Refs == nil || in.Proof != "" {
				return nil, f, in, invalid
			}
			f.Refs = map[string]bool{}
			for _, ref := range in.Refs {
				if f.Refs[ref] || ref == "" {
					return nil, f, in, invalid
				}
				f.Refs[ref] = true
			}
		case "exact":
			if in.Proof == "" || in.Refs != nil || q.Get("part") == "drawdown" {
				return nil, f, in, invalid
			}
		default:
			return nil, f, in, invalid
		}
	}
	return q, f, in, nil
}
func (s *service) tradeView(w http.ResponseWriter, r *http.Request) {
	u, _ := r.Context().Value(workspaceIdentity{}).(identity)
	if !checkViewRequest(w, r, u) {
		return
	}
	if u.Demo != s.demo || !u.Guest && u.Admin == s.member {
		writeError(w, 403, "空间不可用")
		return
	}
	q, f, in, e := parseView(w, r)
	if e != nil {
		var large *http.MaxBytesError
		if errors.As(e, &large) {
			writeError(w, 413, "交易范围过大")
		} else {
			writeError(w, 400, "请选择有效的交易范围")
		}
		return
	}
	full := len(q) == 0 && r.Method == "GET"
	versions := r.Header.Values("X-Trade-Snapshot")
	if len(versions) > 1 || !full && r.Header.Get("X-Trade-Snapshot") == "" {
		writeError(w, 400, "请先读取交易快照")
		return
	}
	var draw *tradeapp.Filter
	if q.Get("part") == "drawdown" {
		draw = &f
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	b, err := s.readBook(ctx, draw)
	if err != nil {
		switch {
		case errors.Is(err, review.ErrStale):
			writeError(w, 409, "交易归属不完整，请核对分组")
		case errors.Is(err, review.ErrNotReady) || ctx.Err() != nil:
			writeError(w, 503, "交易暂不可用，请稍后重试")
		default:
			writeError(w, 500, "读取交易失败")
		}
		return
	}
	stale := func() { writeError(w, 409, "交易或分组已变化，请刷新后重试") }
	if len(versions) > 0 && versions[0] != b.token {
		stale()
		return
	}
	for ref := range f.Refs {
		if b.Closings[ref] == nil {
			stale()
			return
		}
	}
	var d tradeapp.Drawdown
	if draw != nil {
		f, d = b.DrawdownScope(f, b.draw.Matched, b.draw.Other, b.draw.Covered)
	}
	var rows []*tradeapp.Transaction
	if in.Mode == "exact" {
		proof, ok := lookupReceipt(ctx, in.Proof, nil)
		if !ok {
			stale()
			return
		}
		rows, ok = proof.selectRows(b, f)
		if !ok {
			stale()
			return
		}
	} else {
		rows = b.Select(f)
	}
	if q.Get("part") == "chart" {
		var omit []string
		if raw := q.Get("omit"); raw != "" && (len(raw) > 65536 || json.Unmarshal([]byte(raw), &omit) != nil) {
			writeError(w, 400, "链路范围无效")
			return
		}
		days, ok := tradeapp.Chart(rows, q.Get("symbol"), q.Get("position"), q.Get("focus"), q.Get("from"), q.Get("to"), omit...)
		if !ok {
			stale()
			return
		}
		writeJSON(w, 200, map[string]any{"schemaVersion": 1, "snapshot": b.token, "days": days})
		return
	}
	page := b.page(rows, full)
	if draw != nil {
		d.Fill(rows, f.From)
		page.Drawdown = &d
	}
	writeJSON(w, 200, page)
}
