package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/ledger"
)

func TestPMCCStrategyArchivesLegsAndRollCash(t *testing.T) {
	t.Setenv("HUIKAN_PMCC", "1")
	db, err := openDatabase(filepath.Join(t.TempDir(), "pmcc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &service{db: db}
	ctx := context.Background()
	const fields = ` currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" underlyingSymbol="SPY" multiplier="100" putCall="C" ibCommissionCurrency="USD" ibCommission="-1"`
	long := fields + ` conid="1" expiry="20270115" strike="450"`
	old := fields + ` conid="2" expiry="20260123" strike="550"`
	next := fields + ` conid="3" expiry="20260220" strike="560"`
	report := []byte(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" fromDate="20260101" toDate="20260131"><Trades>
		<Trade` + long + ` tradeID="1" dateTime="20260102;110000" buySell="BUY" openCloseIndicator="O" quantity="1" tradePrice="10"/>
		<Trade` + old + ` tradeID="2" dateTime="20260102;110100" buySell="SELL" openCloseIndicator="O" quantity="-1" tradePrice="2"/>
		<Trade` + old + ` tradeID="3" dateTime="20260109;100000" buySell="BUY" openCloseIndicator="C" quantity="1" tradePrice="2.5"/>
		<Trade` + next + ` tradeID="4" dateTime="20260109;100100" buySell="SELL" openCloseIndicator="O" quantity="-1" tradePrice="3"/>
		</Trades></FlexStatement></FlexStatements></FlexQueryResponse>`)
	dates := calendar.Range{From: "2026-01-01", To: "2026-01-31"}
	fills, accounts, skipped, err := ingestion.ParseTradeBackfillBatch(report, dates)
	if err != nil {
		t.Fatal(err)
	}
	batch := ingestion.TradeBackfillBatch{Range: dates, Status: "done", Accounts: accounts, Skipped: skipped}
	job := &ingestion.TradeBackfill{ConfigKey: "test", Batches: []ingestion.TradeBackfillBatch{batch}}
	if err := app.ingest().SaveTradeBackfillBatch(ctx, job, &batch, fills); err != nil {
		t.Fatal(err)
	}
	if err := app.ingest().ApplyTradeBackfill(ctx, job); err != nil {
		t.Fatal(err)
	}
	roll := pmccRoll{From: ledger.CloseKey("U123", "2"), Close: ledger.CloseKey("U123", "3"), To: ledger.CloseKey("U123", "4")}
	request := pmccStrategy{Name: "SPY PMCC", Legs: []string{ledger.CloseKey("U123", "1"), roll.From, roll.To}, Rolls: []pmccRoll{roll}}
	save := func(strategy pmccStrategy) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(strategy)
		r := httptest.NewRequest(http.MethodPost, "/api/pmcc", strings.NewReader(string(payload)))
		r.Header.Set("X-PMCC", "1")
		w := httptest.NewRecorder()
		app.handleAPI(w, r)
		return w
	}
	if w := save(request); w.Code != http.StatusOK {
		t.Fatalf("save strategy: %d %s", w.Code, w.Body.String())
	}
	if w := save(request); w.Code != http.StatusConflict {
		t.Fatalf("shared leg assigned twice: %d %s", w.Code, w.Body.String())
	}
	w := serveAPI(t, app, http.MethodGet, "/api/pmcc", "")
	var output struct {
		Legs       []pmccLeg      `json:"legs"`
		Strategies []pmccStrategy `json:"strategies"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &output); err != nil || w.Code != http.StatusOK || len(output.Strategies) != 1 || len(output.Legs) != 3 {
		t.Fatalf("unexpected persisted strategy: %d %s", w.Code, w.Body.String())
	}
	byID := make(map[string]pmccLeg)
	for _, leg := range output.Legs {
		byID[leg.ID] = leg
	}
	closed, found := pmccRollClose(byID[roll.From], byID[roll.To], roll.Close)
	if !found || closed.Realized != -52 || closed.Cash+byID[roll.To].OpenCash != 48 {
		t.Fatalf("mixed up the roll's realized P/L and cash flow: %+v", closed)
	}
	invalid := output.Strategies[0]
	invalid.Rolls[0].Close = "unknown"
	if w := save(invalid); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid roll confirmed: %d %s", w.Code, w.Body.String())
	}
}
