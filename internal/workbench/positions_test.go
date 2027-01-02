package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/positions"
)

func positionFixture(t *testing.T) *service {
	t.Helper()
	t.Setenv("IBKR_FLEX_POSITIONS_QUERY_ID", "invalid")
	db, err := openDatabase(filepath.Join(t.TempDir(), "positions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &service{db: db}
}

func seedPositions(t *testing.T, s *service) {
	t.Helper()
	raw := `<FlexQueryResponse><FlexStatements><FlexStatement accountId="A" toDate="20251201"><OpenPositions>
 <OpenPosition levelOfDetail="SUMMARY" assetCategory="OPT" currency="USD" reportDate="20251201" conid="1" underlyingSymbol="QQQ" strike="500" expiry="20251208" putCall="P" side="SHORT" position="2" multiplier="100" costBasisPrice="2.5" costBasisMoney="-500" markPrice="1.2" positionValue="-240"/>
 <OpenPosition levelOfDetail="SUMMARY" assetCategory="OPT" currency="USD" reportDate="20251201" conid="2" underlyingSymbol="QQQ" strike="510" expiry="20251204" putCall="C" side="LONG" position="4" multiplier="10" costBasisPrice="invalid" fifoPnlUnrealized="0"/>
 </OpenPositions></FlexStatement><FlexStatement accountId="B" toDate="20251201"><OpenPositions/></FlexStatement></FlexStatements></FlexQueryResponse>`
	days, _, err := ingestion.ParsePositionReport([]byte(raw), calendar.Range{}, "2025-12-02")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err = s.ingest().SavePositionReport(context.Background(), days, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPositions(t *testing.T) {
	s := positionFixture(t)
	read := func() positionReport {
		r, err := s.positions(context.Background(), "", "2025-12-02")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := read(); r.Date != "" || r.Configured {
		t.Fatal(r)
	}
	seedPositions(t, s)
	r := read()
	if r.Account != "A" || r.Date != "2025-12-01" || r.Target == r.Date || len(r.Rows) != 2 {
		t.Fatal(r)
	}
	for _, v := range r.Rows {
		switch v.ID {
		case "1":
			if v.Quantity != -2 || *v.Net != -240 || *v.PnL != 260 || v.Source != "估算" || *v.DTE != 7 || v.Issue != "" {
				t.Fatal(v)
			}
		case "2":
			if v.Quantity != 4 || v.Net != nil || v.Cost != nil || *v.PnL != 0 || v.Source != "券商" {
				t.Fatal(v)
			}
		}
	}
	if w := serveAPI(t, s, "GET", "/api/positions?account=other", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := serveAPI(t, s, "POST", "/api/positions", ""); w.Code != 405 {
		t.Fatal(w.Code)
	}
	if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{{Account: "A", Date: "2025-12-02", Positions: map[string]pmccPosition{}}}, nil); err != nil {
		t.Fatal(err)
	}
	if r := read(); r.Date != "2025-12-02" || len(r.Rows) != 0 {
		t.Fatal(r)
	}
}

func TestPositionsLegacy(t *testing.T) {
	s := positionFixture(t)
	if _, err := s.db.Exec(`INSERT INTO pmcc_position_days VALUES('A','2025-12-01','{"account":"A","date":"2025-12-01","positions":{"1":{"quantity":4,"multiplier":10,"mark":2},"2":{"quantity":1,"multiplier":100}}}')`); err != nil {
		t.Fatal(err)
	}
	for _, day := range []string{"2025-12-01", "2025-12-02"} {
		symbol := "SPY"
		if day > "2025-12-01" {
			symbol = "OTHER"
		}
		raw, _ := json.Marshal(ingestion.Execution{Account: "A", Category: "OPT", Currency: "USD", Contract: "1", Right: "C", Underlying: symbol, Expiry: "20251201", Strike: "500", Multiplier: "10"})
		if _, err := s.db.Exec("INSERT INTO ibkr_trade_executions VALUES('key','A',?,?,?)", day, day, raw); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.positions(context.Background(), "A", "2025-12-02")
	if err != nil || len(r.Rows) != 2 {
		t.Fatal(r, err)
	}
	for _, v := range r.Rows {
		if v.ID == "1" && (v.Symbol != "SPY" || *v.DTE != 0 || *v.Net != 80 || v.PnL != nil) {
			t.Fatal(v)
		}
		if v.ID == "2" && (v.Issue == "" || v.DTE != nil) {
			t.Fatal(v)
		}
	}
	p := pmccPosition{Quantity: 4, Multiplier: 10, Mark: ingestion.OptionalAmount("2"), PositionDetails: PositionDetails{Cost: ingestion.OptionalAmount("1"), Expiry: "2025-11-30"}}
	if v := positions.NewRow("1", r.Date, p, nil); *v.PnL != 40 || *v.DTE != -1 {
		t.Fatal(v)
	}
	p.Value = ingestion.OptionalAmount("160")
	if v := positions.NewRow("1", r.Date, p, &positions.ContractFacts{Asset: "ABC"}); v.Net != nil || v.PnL != nil || !strings.Contains(v.Issue, "张数") {
		t.Fatal(v)
	}
}

func TestPositionsBrowser(t *testing.T) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
	}
	s := positionFixture(t)
	seedPositions(t, s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := identity{ID: 1, Admin: true, Available: true}
		r = r.WithContext(context.WithValue(r.Context(), workspaceIdentity{}, u))
		switch r.URL.Path {
		case "/api/me":
			writeJSON(w, 200, map[string]any{"workspaceAvailable": true, "id": 1})
		case "/assets/session.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Write(sessionJS)
		case "/api/agent":
			s.handleAPI(w, r.WithContext(context.WithValue(r.Context(), sessionUserKey{}, int64(1))))
		case "/api/health", "/api/positions", "/api/trades", "/api/ibkr/coverage":
			s.handleAPI(w, r)
		default:
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, 200, []string{})
				return
			}
			serveApp(w, r)
		}
	}))
	defer server.Close()
	out, err := exec.Command(node, "positions.browser.cjs", server.URL).CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
}
