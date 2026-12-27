package workbench

import (
	"encoding/json"
	"reflect"
	"testing"

	accounts "huikan/internal/account"
	"huikan/internal/ledger"
	"huikan/internal/risk"
)

func TestRiskDataGapsDistinguishFundingHoldings(t *testing.T) {
	const target = "2026-12-11"
	const previous = "2026-12-10"
	account := riskAccount{ID: "A", NAVDate: target, Currency: "EUR"}
	adjusted := []accounts.AdjustedPoint{{NAVPoint: accounts.NAVPoint{Date: previous}}}
	want := []riskDataGap{
		{Kind: "cash", Target: target, Through: previous},
		{Kind: "positions", Target: target, Through: previous},
	}
	if got := risk.DataGaps(account, target, previous, adjusted); !reflect.DeepEqual(got, want) {
		t.Fatalf("risk gaps did not distinguish funding from positions: %+v", got)
	}
}

func TestRiskPageSummary(t *testing.T) {
	s, day := stressFixture(t)
	// The dashboard must not parse strategy executions or reject obsolete form parameters.
	if _, err := s.db.Exec("INSERT INTO ibkr_trade_executions VALUES ('test','A','123',?,'invalid')", day.Date); err != nil {
		t.Fatal(err)
	}
	w := serveAPI(t, s, "GET", "/api/risk?account=A&currency=USD&exDate=invalid", "")
	var fields map[string]json.RawMessage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &fields) != nil || fields["account"] == nil || fields["snapshotDate"] == nil {
		t.Fatal(w.Body.String())
	}
	for _, key := range []string{"alerts", "stress", "exDate"} {
		if fields[key] != nil {
			t.Fatal(key)
		}
	}
}

func TestRiskKeepsUnreportedStrategyAccount(t *testing.T) {
	s, day := stressFixture(t)
	stressFill(t, s, "B", day.Date, "2", "123", "C", "100")
	stressFill(t, s, "C", day.Date, "3", "124", "C", "100")
	if _, err := s.db.Exec("INSERT INTO pmcc_strategy_legs VALUES (?,1)", ledger.CloseKey("B", "123")); err != nil {
		t.Fatal(err)
	}
	w := serveAPI(t, s, "GET", "/api/risk?account=B&currency=USD", "")
	var got riskReport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Account == nil || got.Account.ID != "B" || len(got.Accounts) != 2 || len(got.DataGaps) != 2 {
		t.Fatal(w.Body.String())
	}
}
