package risk

import (
	"context"
	"errors"
	"testing"
)

func TestStressFallbackKeepsTargetAndSymbol(t *testing.T) {
	const target = "2026-01-06"
	calls := 0
	got, err := EvaluateStress(context.Background(), target, "", .10, false, Grid{}, func(date, symbol string) (Stress, error) {
		calls++
		if calls > 2 || (calls == 2 && (symbol != "ABC" || date != "2026-01-05")) {
			t.Fatal(date, symbol)
		}
		return Stress{Target: date, Date: date, Book: Book{Symbol: "ABC", Contracts: []Contract{heatLeg("2026-04-17", "C", 100, 6, 1)}}}, nil
	}, func(symbol, date string) (Quote, error) {
		if date == target {
			return Quote{}, errors.New("missing close")
		}
		return Quote{Price: 100, Source: "local"}, nil
	})
	if err != nil || got.Date != "2026-01-05" || got.Target != target || got.FallbackReason != "missing close" || got.Covered != 1 {
		t.Fatal(got, err)
	}
}
