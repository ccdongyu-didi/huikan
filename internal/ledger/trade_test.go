package ledger

import (
	"testing"
	"time"
)

func TestRealizedZeroAndLocalDate(t *testing.T) {
	today := time.Date(2026, 1, 2, 0, 0, 0, 0, time.FixedZone("local", 8*3600))
	zero := 0.
	item := Trade{ID: "x", Asset: "ABC", Side: "long", OptionType: "call", Quantity: 1, Strike: 10, Multiplier: 100, Date: "2026-01-02", Expiration: "2026-01-16", IBKRRealized: &zero}
	if err := Validate(&item, today); err != nil {
		t.Fatal(err)
	}
	if Validate(&item, today.Add(-time.Minute)) == nil {
		t.Fatal("future closing accepted")
	}
	item.IBKRRealized = nil
	if Validate(&item, today) == nil {
		t.Fatal("missing entry accepted without broker result")
	}
}
