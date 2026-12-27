package positions

import (
	"encoding/json"
	"testing"
)

func TestSnapshotZeroAndMissing(t *testing.T) {
	var snapshot Snapshot
	err := json.Unmarshal([]byte(`{"account":"A","date":"2026-01-02","positions":{"1":{"quantity":-1,"multiplier":100,"mark":0,"unrealized":0},"2":{"quantity":1,"multiplier":100}}}`), &snapshot)
	if err != nil {
		t.Fatal(err)
	}
	zero := NewRow("1", snapshot.Date, snapshot.Positions["1"], nil)
	missing := NewRow("2", snapshot.Date, snapshot.Positions["2"], nil)
	if zero.Net == nil || *zero.Net != 0 || zero.PnL == nil || *zero.PnL != 0 || missing.Net != nil || missing.PnL != nil {
		t.Fatalf("zero %+v, missing %+v", zero, missing)
	}
}
func TestExecutionConflict(t *testing.T) {
	var f ContractFacts
	f.MergeExecution(ContractFacts{Asset: "ABC", Multiplier: 100})
	f.MergeExecution(ContractFacts{Asset: "XYZ", Multiplier: 100})
	row := NewRow("1", "2026-01-02", Position{}, &f)
	if row.Symbol != "" || len(f.Conflicts) != 1 || f.Conflicts[0] != "标的" {
		t.Fatalf("%+v %+v", row, f)
	}
}
