package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pmccTestLeg(id, side, expiration string, quantity float64) pmccLeg {
	return pmccLeg{
		ID: id, Account: "U123", Asset: "SPY", Side: side, Quantity: quantity,
		Date: "2026-11-16", Expiration: expiration, Strike: 650, Multiplier: 100,
		contract: id, clock: pmccClock{"2026-11-16", "10:00:00", id},
	}
}

func TestPMCCCoverageCountsSimultaneousShortsAndPartialLongClosures(t *testing.T) {
	long := pmccTestLeg("long", "long", "2027-01-15", 2)
	first := pmccTestLeg("old", "short", "2026-12-18", 1)
	first.clock.Time = "10:01:00"
	next := pmccTestLeg("new", "short", "2026-12-23", 2)
	next.Date, next.clock = "2026-11-17", pmccClock{"2026-11-17", "11:00:00", "next"}
	strategy := pmccStrategy{ID: 1, Name: "SPY PMCC", Legs: []string{long.ID, first.ID, next.ID}}
	legs := []pmccLeg{long, first, next}

	if err := validatePMCC(strategy, legs); err == nil {
		t.Fatal("two overlapping shorts over-allocated the same long")
	}
	legs[1].Closes = []pmccClose{{Date: next.Date, Quantity: 1, clock: pmccClock{next.Date, "11:05:00", "close"}}}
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
	_, events, err := parsePMCCFlex([]byte(report), reviewRange{}, target)
	if err != nil || len(events) != 2 {
		t.Fatalf("cannot parse Flex settlement events: %v", err)
	}
	legs := []pmccLeg{long, short}
	strategies := []pmccStrategy{{ID: 1, Name: "SPY", Legs: []string{long.ID, short.ID}}}
	before := pmccStatuses(strategies, legs, nil, target)[1]
	if before.State != "待核对" || before.ShortQuantity != 1 || before.Total != nil {
		t.Fatalf("passed expiry without a confirmed settlement: %+v", before)
	}
	archive := events[0]
	archive.Clock = pmccClock{target, "16:00:00", "90"}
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

func TestPMCCPositionImportUpdatesExistingStrategy(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "pmcc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &service{db: db}
	target := pmccTargetDate()
	date, _ := time.Parse(time.DateOnly, target)
	compact, expiry := date.Format("20060102"), date.AddDate(1, 0, 0).Format("20060102")
	report := fmt.Sprintf(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" fromDate="%s" toDate="%s"><Trades>
	<Trade currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="1" underlyingSymbol="SPY" expiry="%s" strike="650" multiplier="100" putCall="C" tradeID="1" dateTime="%s;100000" buySell="BUY" openCloseIndicator="O" quantity="1" tradePrice="100" ibCommission="-1"/>
	</Trades></FlexStatement></FlexStatements></FlexQueryResponse>`, compact, compact, expiry, compact)
	dates := reviewRange{From: target, To: target}
	fills, accounts, skipped, err := parseTradeBackfillBatch([]byte(report), dates)
	if err != nil {
		t.Fatal(err)
	}
	batch := tradeBackfillBatch{Range: dates, Status: "done", Accounts: accounts, Skipped: skipped}
	job := &tradeBackfill{key: "test", Batches: []tradeBackfillBatch{batch}}
	if err := app.saveTradeBackfillBatch(context.Background(), job, &batch, fills); err != nil {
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
	payload, _ := json.Marshal(pmccStrategy{Name: "SPY", Legs: []string{ibkrCloseKey("U123", "1")}})
	if w := submit("/api/pmcc", string(payload)); w.Code != http.StatusOK {
		t.Fatalf("cannot save legacy strategy: %s", w.Body.String())
	}
	snapshot := fmt.Sprintf(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" toDate="%s"><OpenPositions>
	<OpenPosition currency="USD" assetCategory="OPT" reportDate="%s" conid="1" position="1" side="Long" multiplier="100" markPrice="110" levelOfDetail="SUMMARY"/>
	</OpenPositions></FlexStatement></FlexStatements></FlexQueryResponse>`, compact, compact)
	for range 2 {
		if w := submit("/api/pmcc/positions/import", snapshot); w.Code != http.StatusOK {
			t.Fatalf("snapshot import failed: %s", w.Body.String())
		}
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
}
