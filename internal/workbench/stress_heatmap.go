package workbench

import (
	"errors"
	"net/url"
	"slices"
	"strconv"

	"huikan/internal/risk"
)

func parseHeatRequest(q url.Values, radius *float64) (risk.Grid, error) {
	if !q.Has("view") && !q.Has("days") && !q.Has("path") {
		return risk.Grid{}, nil
	}
	h := risk.Grid{Days: 180, Path: "linear"}
	if q.Has("days") {
		h.Days, _ = strconv.Atoi(q.Get("days"))
	}
	if q.Has("path") {
		h.Path = q.Get("path")
	}
	if !q.Has("range") {
		*radius = .2
	}
	if len(q["view"]) != 1 || q.Get("view") != "heatmap" || q.Has("amount") ||
		len(q["days"]) > 1 || len(q["path"]) > 1 || !risk.ValidHorizon(h.Days) ||
		(h.Path != "linear" && h.Path != "instant") ||
		!slices.Contains([]float64{.05, .1, .2, .3}, *radius) {
		return risk.Grid{}, errors.New("请选择有效的热力图范围、时间与价格路径")
	}
	return h, nil
}
