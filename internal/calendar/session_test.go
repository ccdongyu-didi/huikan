package calendar

import (
	"testing"
	"time"
)

func TestCompletedSessionUsesNewYorkAndEarlyClose(t *testing.T) {
	for input, want := range map[string]string{
		"2026-12-11T20:59:00Z": "2026-12-10",
		"2026-12-11T21:00:00Z": "2026-12-11",
		"2026-12-12T23:00:00Z": "2026-12-11",
		"2025-11-28T17:59:00Z": "2025-11-26",
		"2025-11-28T18:00:00Z": "2025-11-28",
	} {
		now, _ := time.Parse(time.RFC3339, input)
		if result := CompletedSession(now); result != want {
			t.Errorf("%s: got %s, want %s", input, result, want)
		}
	}
}

func TestCrossYear(t *testing.T) {
	got := Sessions("2025-12-31", "2026-01-04")
	if len(got) != 2 || got[0] != "2025-12-31" || got[1] != "2026-01-02" {
		t.Fatal(got)
	}
}
