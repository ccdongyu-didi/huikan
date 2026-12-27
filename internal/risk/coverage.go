package risk

import (
	"huikan/internal/account"
)

type Account = account.Summary

type DataGap struct {
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	Through string `json:"through,omitempty"`
}

func DataGaps(account Account, target, snapshot string, adjusted []account.AdjustedPoint) []DataGap {
	gaps := []DataGap{}
	if account.NAVDate < target {
		gaps = append(gaps, DataGap{Kind: "nav", Target: target, Through: account.NAVDate})
	}
	var reconciled string
	if len(adjusted) > 0 {
		reconciled = adjusted[len(adjusted)-1].Date
	}
	if account.NAVDate != "" && reconciled < account.NAVDate {
		gaps = append(gaps, DataGap{Kind: "cash", Target: account.NAVDate, Through: reconciled})
	}
	if snapshot != target {
		gaps = append(gaps, DataGap{Kind: "positions", Target: target, Through: snapshot})
	}
	return gaps
}

// CurrentDrawdown uses the latest reconciled profit series, resetting at each baseline.
func CurrentDrawdown(points []account.AdjustedPoint) *float64 {
	if len(points) == 0 {
		return nil
	}
	peak := points[0]
	for _, point := range points[1:] {
		if point.Baseline != peak.Baseline || point.Profit >= peak.Profit-1e-7 {
			peak = point
		}
	}
	amount := peak.Profit - points[len(points)-1].Profit
	return &amount
}
