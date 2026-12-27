package ingestion

import (
	"slices"
	"testing"

	"huikan/internal/calendar"
)

func TestInclusiveGaps(t *testing.T) {
	got := CoverageGaps([]calendar.Range{{From: "2025-12-31", To: "2026-01-01"}}, "2025-12-30", "2026-01-02")
	want := []calendar.Range{{From: "2025-12-30", To: "2025-12-30"}, {From: "2026-01-02", To: "2026-01-02"}}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
}
