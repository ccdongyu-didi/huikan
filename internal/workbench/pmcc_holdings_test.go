package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/ledger"
	"huikan/internal/market"
)

func pmccTestLeg(id, side, expiration string, quantity float64) pmccLeg {
	return pmccLeg{
		ID: id, Account: "U123", Asset: "SPY", Side: side, Quantity: quantity,
		Date: "2026-11-16", Expiration: expiration, Strike: 650, Multiplier: 100,
		contract: id, clock: pmccClock{Date: "2026-11-16", Time: "10:00:00", ID: id},
	}
}

func TestPMCCCoverageCountsSimultaneousShortsAndPartialLongClosures(t *testing.T) {
	long := pmccTestLeg("long", "long", "2027-01-15", 2)
	first := pmccTestLeg("old", "short", "2026-12-18", 1)
	first.clock.Time = "10:01:00"
	next := pmccTestLeg("new", "short", "2026-12-23", 2)
	next.Date, next.clock = "2026-11-17", pmccClock{Date: "2026-11-17", Time: "11:00:00", ID: "next"}
	strategy := pmccStrategy{ID: 1, Name: "SPY PMCC", Legs: []string{long.ID, first.ID, next.ID}}
	legs := []pmccLeg{long, first, next}

	if err := validatePMCC(strategy, legs); err == nil {
		t.Fatal("two overlapping shorts over-allocated the same long")
	}
	legs[1].Closes = []pmccClose{{Date: next.Date, Quantity: 1, clock: pmccClock{Date: next.Date, Time: "11:05:00", ID: "close"}}}
	if err := validatePMCC(strategy, legs); err == nil {
		t.Fatal("later same-day buyback freed coverage before it occurred")
	}
	legs[1].Closes[0].clock.Time = "10:55:00"
	if err := validatePMCC(strategy, legs); err != nil {
		t.Fatal(err)
	}
	legs[0].Closes = []pmccClose{{Date: "2026-11-18", Quantity: 1}}
	status := pmccStatuses([]pmccStrategy{strategy}, legs, nil, "2026-11-18")[1]
	if status.LongQuantity != 1 || status.ShortQuantity != 2 || status.Uncovered != 1 || status.Total != nil {
		t.Fatalf("unexpected remaining exposure: %+v", status)
	}
}

func TestPMCCValuationUsesRemainingCostAndFreshReconciledMarks(t *testing.T) {
	const target = "2026-12-11"
	long := pmccTestLeg("long", "long", "2027-01-15", 2)
	long.Price, long.Fees = 100, 2
	long.Closes = []pmccClose{{Date: target, Quantity: 1, Realized: 998}}
	short := pmccTestLeg("short", "short", "2026-12-18", 1)
	short.Price, short.Fees, short.OpenCash = 10, 1, 999
	strategies := []pmccStrategy{{ID: 1, Name: "SPY", Legs: []string{long.ID, short.ID}}}
	legs := []pmccLeg{long, short}
	markLong, markShort := 125.0, 12.0
	accountSnapshot := pmccPositionDay{Account: long.Account, Date: target, Positions: map[string]pmccPosition{
		long.contract:  {Quantity: 1, Multiplier: 100, Mark: &markLong},
		short.contract: {Quantity: -1, Multiplier: 100, Mark: &markShort},
	}}
	snapshots := map[string]pmccPositionDay{long.Account: accountSnapshot}
	projection := func() pmccStatus { return pmccStatuses(strategies, legs, snapshots, target)[1] }
	if status := projection(); status.Total == nil || *status.Total != 3296 ||
		status.Unrealized == nil || *status.Unrealized != 2298 || status.LongRealized != 998 || status.ShortCash != 999 {
		t.Fatalf("valuation double-counted cash or lost open costs: %+v", status)
	}
	// A second strategy can own another opening in the same contract. Account-level
	// quantity is used to reconcile both while each strategy values only its own leg.
	otherOpening := pmccTestLeg("other", "long", "2027-01-15", 1)
	otherOpening.contract = long.contract
	legs = append(legs, otherOpening)
	accountSnapshot.Positions[long.contract] = pmccPosition{Quantity: 2, Multiplier: 100, Mark: &markLong}
	if status := projection(); status.Total == nil || *status.Total != 3296 {
		t.Fatalf("account-level mark did not allocate to strategy quantity: %+v", status)
	}

	accountSnapshot.Positions[long.contract] = pmccPosition{Quantity: 1, Multiplier: 100, Mark: &markLong}
	if status := projection(); status.Total != nil || status.State != "待核对" || !strings.Contains(strings.Join(status.Review, " "), "张数不一致") {
		t.Fatalf("unreconciled quantity used for valuation: %+v", status)
	}
	accountSnapshot.Positions[long.contract] = pmccPosition{Quantity: 2, Multiplier: 100}
	if status := projection(); status.Total != nil || status.Unrealized != nil ||
		status.LongQuantity != 1 || !strings.Contains(strings.Join(status.Review, " "), "缺少日终报价") {
		t.Fatalf("missing mark should preserve holdings with an explicit reason: %+v", status)
	}
	accountSnapshot.Date = "2026-12-10"
	snapshots[long.Account] = accountSnapshot
	if status := projection(); status.Total != nil || !strings.Contains(strings.Join(status.Review, " "), "快照待更新") {
		t.Fatalf("stale snapshot used for valuation: %+v", status)
	}
}

func TestPMCCSettlementsPreserveEvidenceAndDeduplicate(t *testing.T) {
	const target = "2026-12-11"
	long := pmccTestLeg("long", "long", "2027-01-15", 1)
	short := pmccTestLeg("short", "short", target, 1)
	short.Price, short.OpenCash, short.Fees = 2, 199, 1
	report := `<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" fromDate="20261201" toDate="20261211"><OptionEAE>
	<OptionEAE assetCategory="OPT" currency="USD" putCall="C" conid="short" date="20261211" transactionType="Expiration" quantity="1" tradePrice="0" commisionsAndTax="0" tradeID="100"/>
	<OptionEAE assetCategory="OPT" currency="USD" putCall="C" conid="long" date="20261211" transactionType="Exercise" quantity="-1" tradeID="101"/>
	</OptionEAE></FlexStatement></FlexStatements></FlexQueryResponse>`
	_, events, err := ingestion.ParsePositionReport([]byte(report), calendar.Range{}, target)
	if err != nil || len(events) != 2 {
		t.Fatalf("cannot parse Flex settlement events: %v", err)
	}
	legs := []pmccLeg{long, short}
	strategies := []pmccStrategy{{ID: 1, Name: "SPY", Legs: []string{long.ID, short.ID}}}
	before := pmccStatuses(strategies, legs, nil, target)[1]
	if before.State != "待核对" || before.ShortQuantity != 1 || before.Total != nil || !slices.Contains(before.DataIssues, "settlement") {
		t.Fatalf("passed expiry without a confirmed settlement: %+v", before)
	}
	archive := events[0]
	archive.Clock = pmccClock{Date: target, Time: "16:00:00", ID: "90"}
	archive.ID, archive.Side = "archive-expiry", "short"
	applyPMCCSettlements(legs, map[string]pmccSettlement{archive.ID: archive}, events)
	status := pmccStatuses(strategies, legs, nil, target)[1]
	if status.Total != nil || status.LongQuantity != 0 || status.ShortQuantity != 0 ||
		status.ShortRealized != 199 || len(legs[1].Closes) != 1 || legs[1].Closes[0].Kind != "expiration" ||
		len(legs[0].Closes) != 1 || !legs[0].Closes[0].Unpriced {
		t.Fatalf("expiration counted twice or exercise lost evidence: %+v", status)
	}
	if !strings.Contains(strings.Join(status.Review, " "), "交割头寸") {
		t.Fatalf("missing exercise review: %+v", status)
	}
	assignment := events[1]
	assignment.ID, assignment.Kind, assignment.Side, assignment.Contract = "assignment", "assignment", "short", short.contract
	assigned := []pmccLeg{short}
	applyPMCCSettlements(assigned, nil, []pmccSettlement{assignment})
	if len(assigned[0].Closes) != 1 || assigned[0].Closes[0].Kind != "assignment" || !assigned[0].Closes[0].Unpriced {
		t.Fatalf("missing assignment evidence: %+v", assigned)
	}
}

func pmccPositionFixture(t *testing.T) (*service, string, func(string, string) *httptest.ResponseRecorder) {
	t.Helper()
	t.Setenv("HUIKAN_PMCC", "1")
	db, err := openDatabase(filepath.Join(t.TempDir(), "pmcc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	app := &service{db: db}
	target := latestCompletedSession()
	date, _ := time.Parse(time.DateOnly, target)
	olderDate := calendar.PreviousSession(date)
	older := olderDate.Format("20060102")
	compact, expiry := date.Format("20060102"), date.AddDate(1, 0, 0).Format("20060102")
	report := fmt.Sprintf(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" fromDate="%s" toDate="%s"><Trades>
	<Trade currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="1" underlyingSymbol="SPY" expiry="%s" strike="650" multiplier="100" putCall="C" tradeID="1" dateTime="%s;100000" buySell="BUY" openCloseIndicator="O" quantity="1" tradePrice="100" ibCommission="-1"/>
	</Trades></FlexStatement></FlexStatements></FlexQueryResponse>`, older, compact, expiry, older)
	dates := calendar.Range{From: olderDate.Format(time.DateOnly), To: target}
	fills, accounts, skipped, err := ingestion.ParseTradeBackfillBatch([]byte(report), dates)
	if err != nil {
		t.Fatal(err)
	}
	batch := ingestion.TradeBackfillBatch{Range: dates, Status: "done", Accounts: accounts, Skipped: skipped}
	job := &ingestion.TradeBackfill{ConfigKey: "test", Batches: []ingestion.TradeBackfillBatch{batch}}
	if err := app.ingest().SaveTradeBackfillBatch(context.Background(), job, &batch, fills); err != nil {
		t.Fatal(err)
	}
	submit := func(route, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, route, strings.NewReader(body))
		request.Header.Set("X-PMCC", "1")
		response := httptest.NewRecorder()
		app.handleAPI(response, request)
		return response
	}
	// Simulate an existing SQLite PMCC strategy with a position left open.
	payload, _ := json.Marshal(pmccStrategy{Name: "SPY", Legs: []string{ledger.CloseKey("U123", "1")}})
	if w := submit("/api/pmcc", string(payload)); w.Code != http.StatusOK {
		t.Fatalf("cannot save legacy strategy: %s", w.Body.String())
	}
	snapshot := fmt.Sprintf(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" toDate="%s"><OpenPositions>
	<OpenPosition currency="USD" assetCategory="OPT" reportDate="%s" conid="1" position="1" side="Long" multiplier="100" markPrice="110" levelOfDetail="SUMMARY"/>
	</OpenPositions></FlexStatement></FlexStatements></FlexQueryResponse>`, compact, compact)
	return app, snapshot, submit
}

func TestPMCCPositionImportUpdatesExistingStrategy(t *testing.T) {
	mockQuotes(t, snapshotHTTP)
	app, snapshot, submit := pmccPositionFixture(t)
	target := latestCompletedSession()
	date, _ := time.Parse(time.DateOnly, target)
	olderDate := calendar.PreviousSession(date)
	older := olderDate.Format("20060102")
	compact := date.Format("20060102")
	getResidual := func() pmccResidualReport {
		t.Helper()
		w := serveAPI(t, app, http.MethodGet, "/api/pmcc/residual?strategyId=1&date="+target, "")
		var result pmccResidualReport
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || len(result.Legs) != 1 {
			t.Fatalf("residual API: %d %s", w.Code, w.Body.String())
		}
		return result
	}

	if w := submit("/api/pmcc/positions/import", strings.ReplaceAll(snapshot, compact, older)); w.Code != http.StatusOK {
		t.Fatalf("historical snapshot import failed: %s", w.Body.String())
	}
	olderSession := olderDate.Format(time.DateOnly)
	oldKey := market.NewRange("SPY", olderDate.AddDate(0, -1, 0).Format(time.DateOnly), olderSession)
	quotes.Primary.Store(oldKey, []spyCandle{{Date: olderSession, Close: 658}}, time.Now().UTC())
	if result := getResidual(); result.Legs[0].Total == nil || *result.Legs[0].Total != 11000 ||
		result.Legs[0].Intrinsic == nil || *result.Legs[0].Intrinsic != 800 || result.Date != olderSession {
		t.Fatalf("residual should use latest available snapshot and same-day spot: %+v", result)
	}
	checkScenario := func(day string) *httptest.ResponseRecorder {
		return submit("/api/pmcc/scenario", fmt.Sprintf(`{"strategyId":1,"snapshotDate":%q,"spot":658}`, day))
	}
	if w := checkScenario(olderSession); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), olderSession) {
		t.Fatalf("older snapshot should support price scenario: %d %s", w.Code, w.Body.String())
	}
	for range 2 {
		if w := submit("/api/pmcc/positions/import", snapshot); w.Code != http.StatusOK {
			t.Fatalf("snapshot import failed: %s", w.Body.String())
		}
	}
	if w := checkScenario(olderSession); w.Code != http.StatusConflict {
		t.Fatalf("out-of-date scenario request should require refreshing: %d %s", w.Code, w.Body.String())
	}
	if w := submit("/api/pmcc/positions/import", strings.Replace(snapshot, `position="1"`, `position="1.5"`, 1)); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid position snapshot accepted: %s", w.Body.String())
	}
	w := serveAPI(t, app, http.MethodGet, "/api/pmcc", "")
	var result struct {
		Statuses map[int64]pmccStatus `json:"statuses"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || len(result.Statuses) != 1 {
		t.Fatalf("tally not available: %d %s", w.Code, w.Body.String())
	}
	status := result.Statuses[1]
	if status.Total == nil || *status.Total != 999 || status.LongQuantity != 1 || status.SnapshotDate != target {
		t.Fatalf("valuation does not use persisted snapshot: %+v", status)
	}
	now := time.Now().UTC()
	key := market.NewRange("SPY", date.AddDate(0, -1, 0).Format(time.DateOnly), target)
	if recent := market.RecentSPY(now); recent.To == target {
		key = recent
	}
	cacheFallback := func(candle spyCandle) {
		quotes.Yahoo.Store(key, []spyCandle{candle}, now)
	}
	cacheFallback(spyCandle{Date: olderSession, Close: 658})
	quotes.Primary.Store(key, []spyCandle{{Date: date.AddDate(0, 0, -1).Format(time.DateOnly), Close: 658}}, now)
	missing := getResidual().Legs[0]
	if missing.Total == nil || *missing.Total != 11000 || missing.Intrinsic != nil || missing.Reason == "" {
		t.Fatalf("missing same-day underlying should retain verified total: %+v", missing)
	}
	cacheFallback(spyCandle{Date: target, Close: 658})
	fallback := getResidual()
	if fallback.Date != target || fallback.Source != "Yahoo Finance" || fallback.Spot == nil || *fallback.Spot != 658 {
		t.Fatalf("expected same-day backup close: %+v", fallback)
	}
	auto := submit("/api/pmcc/scenario", fmt.Sprintf(`{"strategyId":1,"snapshotDate":%q}`, target))
	var scenario pmccScenarioReport
	if auto.Code != http.StatusOK || json.Unmarshal(auto.Body.Bytes(), &scenario) != nil ||
		scenario.Source != "Yahoo Finance" || scenario.Date != target || scenario.BasePrice != 658 {
		t.Fatalf("scenario should reprice with same-day backup close: %d %s", auto.Code, auto.Body.String())
	}
	quotes.Primary.Store(key, []spyCandle{{Date: target, Close: 658}}, now)
	leg := getResidual().Legs[0]
	if leg.Intrinsic == nil || *leg.Intrinsic != 800 || leg.TimeValue == nil || *leg.TimeValue != 10200 {
		t.Fatalf("same-day residual breakdown: %+v", leg)
	}

	settlement := fmt.Sprintf(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" fromDate="%s" toDate="%s"><OptionEAE>
	<OptionEAE assetCategory="OPT" currency="USD" putCall="C" conid="2" date="%s" transactionType="Expiration" quantity="1" tradePrice="0" commisionsAndTax="0" tradeID="100"/>
	</OptionEAE></FlexStatement></FlexStatements></FlexQueryResponse>`, compact, compact, compact)
	for range 2 {
		if w := submit("/api/pmcc/positions/import", settlement); w.Code != http.StatusOK {
			t.Fatalf("standalone settlement import failed: %s", w.Body.String())
		}
	}
	var count int
	if err := app.db.QueryRow("SELECT COUNT(*) FROM pmcc_settlements").Scan(&count); err != nil || count != 1 {
		t.Fatalf("standalone settlement did not deduplicate: %d, %v", count, err)
	}

}

func TestPMCCShowsUnassignedOpenShortsWithoutCountingCoverage(t *testing.T) {
	const target = "2026-12-15"
	long := pmccTestLeg("long", "long", "2027-12-17", 2)
	first := pmccTestLeg("first", "short", "2027-01-29", 1)
	next := pmccTestLeg("next", "short", "2027-02-19", 2)
	next.Closes = []pmccClose{{Date: target, Quantity: 1}}
	otherStrategy := pmccTestLeg("owned", "short", "2027-02-19", 1)
	expired := pmccTestLeg("expired", "short", target, 1)
	otherAsset := pmccTestLeg("other-asset", "short", "2027-02-19", 1)
	otherAsset.Asset = "QQQ"
	otherAccount := pmccTestLeg("other-account", "short", "2027-02-19", 1)
	otherAccount.Account = "different"
	future := pmccTestLeg("future", "short", "2027-02-19", 1)
	future.Date = "2026-12-16"
	legs := []pmccLeg{long, first, next, otherStrategy, expired, otherAsset, otherAccount, future}
	strategies := []pmccStrategy{{ID: 1, Legs: []string{long.ID}}, {ID: 2, Legs: []string{otherStrategy.ID}}}
	status := pmccStatuses(strategies, legs, nil, target)[1]
	expected := []pmccUnassignedShort{{ID: first.ID, Quantity: 1}, {ID: next.ID, Quantity: 1}}
	if !slices.Equal(status.UnassignedShorts, expected) || status.ShortQuantity != 0 || status.Uncovered != 0 {
		t.Fatalf("unassigned shorts should stay separate from strategy coverage: %+v", status)
	}

	strategies[0].Legs = append(strategies[0].Legs, first.ID, next.ID)
	status = pmccStatuses(strategies, legs, nil, target)[1]
	if len(status.UnassignedShorts) != 0 || status.ShortQuantity != 2 || status.Uncovered != 0 {
		t.Fatalf("assigned short legs should enter coverage: %+v", status)
	}
}

func TestPMCCCoverageChecksRollAtEndOfReportedSecond(t *testing.T) {
	const day = "2026-12-15"
	long := pmccTestLeg("long", "long", "2027-12-17", 1)
	old := pmccTestLeg("old", "short", "2027-01-15", 1)
	next := pmccTestLeg("next", "short", "2027-02-19", 1)
	next.Date, next.clock = day, pmccClock{Date: day, Time: "09:35:32", ID: "101"}
	old.Closes = []pmccClose{{Date: day, Quantity: 1, clock: pmccClock{Date: day, Time: "09:35:32", ID: "102"}}}
	strategy := pmccStrategy{Name: "SPY", Legs: []string{long.ID, old.ID, next.ID}}
	legs := []pmccLeg{long, old, next}

	if err := validatePMCC(strategy, legs); err != nil {
		t.Fatalf("same-second roll rejected: %v", err)
	}
	for _, later := range []string{"09:35:33", ""} {
		legs[1].Closes[0].clock.Time = later
		if err := validatePMCC(strategy, legs); err == nil {
			t.Fatalf("expected coverage rejection for close time %q", later)
		}
	}
}
