package account

import (
	"testing"

	"huikan/internal/calendar"
)

func TestAdjustedNAVDoesNotCrossUnverifiedGap(t *testing.T) {
	points := []NAVPoint{
		{Date: "2026-01-02", NAV: 100},
		{Date: "2026-01-03", NAV: 102},
		{Date: "2026-01-05", NAV: 200},
		{Date: "2026-01-07", NAV: 205},
	}
	periods := []calendar.Range{{From: "2026-01-02", To: "2026-01-03"}, {From: "2026-01-05", To: "2026-01-06"}, {From: "2026-01-07", To: "2026-01-08"}}
	result := AdjustNAV(points, []CashFlowDay{{Date: "2026-01-07", Deposits: 2}}, periods)
	if len(result) != 2 || result[0].Baseline != "2026-01-05" || result[1].Profit != 3 {
		t.Fatalf("unexpected baseline across uncovered dates: %+v", result)
	}
}
