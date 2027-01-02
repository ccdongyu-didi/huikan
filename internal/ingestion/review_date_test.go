package ingestion

import (
	"testing"
	"time"
)

func reviewExecution() Execution {
	return Execution{Account: "A", Contract: "101", ID: "exit", Underlying: "SPY", Category: "OPT", Currency: "USD",
		Expiry: "20270115", Strike: "600", Right: "C", Multiplier: "100", DateTime: "20270101;010000",
		Action: "SELL", Position: "C", Quantity: "-1", Price: "3", Commission: "-1"}
}

func TestReviewExecutionDates(t *testing.T) {
	// No offset is present on the report clock. Reinterpretation in the viewer's zone would lose a day.
	for _, zone := range []string{"Asia/Shanghai", "America/New_York"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(zone, func(t *testing.T) {
			old := time.Local
			time.Local = loc
			defer func() { time.Local = old }()
			src := reviewExecution()
			var fills []Fill
			for _, tc := range []struct{ given, want string }{{"20261231", "2026-12-31"}, {"", "2027-01-01"}, {"20270101", "2027-01-01"}} {
				src.TradeDate = tc.given
				f, err := ParseIBKRFill(src)
				if err != nil || f.Item.Date != tc.want || f.Source.TradeDate != tc.given || f.At.Format("20060102;150405") != src.DateTime {
					t.Fatalf("date %q: %+v %v", tc.given, f, err)
				}
				fills = append(fills, f)
			}
			execs := ledgerExecutions(fills)
			if execs[1] != execs[2] || execs[0].Trade.Date != "2026-12-31" {
				t.Fatal("projection must not invent date provenance", execs)
			}
			src.TradeDate = "20260229"
			if _, err := ParseIBKRFill(src); err == nil {
				t.Fatal("invalid broker date treated as absent")
			}
		})
	}
}
