package workbench

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/market"
	"huikan/internal/strategy/leaps"
)

// Yahoo Finance unadjusted SPY closes and Cboe VIX closes, including indicator warm-up.
//
//go:embed spy_vix_daily.csv
var signalCSV string

var signalHistory = sync.OnceValues(func() ([]leaps.Day, error) {
	return market.ReadCSV(strings.NewReader(signalCSV))
})

type leapsRequest struct {
	Offline       bool                `json:"offline"`
	Mode          string              `json:"mode"`
	From          string              `json:"from"`
	To            string              `json:"to"`
	Settings      *leaps.Settings     `json:"settings"`
	LocalOnly     bool                `json:"localOnly"`
	Options       *leaps.OptionInputs `json:"options"`
	Quotes        []leaps.Quote       `json:"quotes"`
	CoverageGroup string              `json:"coverageGroup"`
}

type leapsPoint struct {
	Source    string   `json:"source,omitempty"`
	VIXSource string   `json:"vixSource,omitempty"`
	Stale     bool     `json:"stale,omitempty"`
	VIXStale  bool     `json:"vixStale,omitempty"`
	Date      string   `json:"date"`
	Close     *float64 `json:"close,omitempty"`
	Trend     *float64 `json:"trend,omitempty"`
	Signals   []string `json:"signals,omitempty"`
}

type leapsCoverage struct {
	From       string `json:"from"`
	To         string `json:"to"`
	Sessions   int    `json:"sessions"`
	CloseCount int    `json:"closeCount"`
	VIXCount   int    `json:"vixCount"`
	FirstClose string `json:"firstClose"`
	LastClose  string `json:"lastClose"`
}

type signalGap struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Reason  string `json:"reason"`
	RetryAt string `json:"retryAt,omitempty"`
}
type signalCoverage struct {
	From    string      `json:"from"`
	To      string      `json:"to"`
	Through string      `json:"through,omitempty"`
	Gaps    []signalGap `json:"gaps"`
}
type leapsReport struct {
	SPYCoverage    signalCoverage       `json:"spyCoverage"`
	VIXCoverage    signalCoverage       `json:"vixCoverage"`
	BuiltinThrough string               `json:"builtinThrough,omitempty"`
	Defaults       leaps.Settings       `json:"defaults"`
	Settings       leaps.Settings       `json:"settings"`
	Mode           string               `json:"mode"`
	From           string               `json:"from"`
	To             string               `json:"to"`
	LatestSession  string               `json:"latestSession"`
	Current        *leaps.Indicators    `json:"current,omitempty"`
	CurrentSource  string               `json:"currentSource"`
	RecentStale    bool                 `json:"recentStale"`
	VIXStale       bool                 `json:"vixStale"`
	Conditions     []leaps.Condition    `json:"conditions"`
	Series         []leapsPoint         `json:"series"`
	Groups         []leaps.Group        `json:"groups"`
	Data           leapsCoverage        `json:"data"`
	ReferenceData  leapsCoverage        `json:"referenceData"`
	PublicVIX      bool                 `json:"publicVix"`
	CoverageGroup  string               `json:"coverageGroup"`
	Options        []leaps.OptionResult `json:"options"`
}

func (s *service) importLEAPSDays(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if r.Header.Get("X-LEAPS-Import") != "1" {
		writeError(w, http.StatusBadRequest, "缺少 LEAPS 导入请求标记")
		return
	}
	ctx := r.Context()
	days, err := market.ReadCompletedCSV(http.MaxBytesReader(w, r.Body, 4<<20), time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.marketStore().SaveDays(ctx, days); err != nil {
		log.Printf("save LEAPS daily data: %v", err)
		writeError(w, http.StatusInternalServerError, "保存行情失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"rows": len(days)})
}

func (s *service) handleLEAPSResearch(w http.ResponseWriter, r *http.Request) {
	var request leapsRequest
	switch r.Method {
	case http.MethodGet:
		request.Offline = guestRequest(r)
	case http.MethodPost:
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil || !errors.Is(decoder.Decode(&struct{}{}), io.EOF) {
			writeError(w, http.StatusBadRequest, "LEAPS 研究配置格式无效")
			return
		}
	default:
		methodNotAllowed(w, http.MethodGet, http.MethodPost)
		return
	}
	now := quotes.Now()
	if guestRequest(r) {
		request.Offline = true
	}
	report := leapsReport{
		Defaults: leaps.Defaults(), Settings: leaps.Defaults(), Series: []leapsPoint{},
		Mode: request.Mode, LatestSession: calendar.CompletedSession(now),
	}
	if request.Settings != nil {
		report.Settings = *request.Settings
	}
	if err := report.Settings.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if report.Mode == "" && request.LocalOnly {
		report.Mode = "reference"
	}
	switch report.Mode {
	case "reference":
		report.Mode, report.From, report.To = "reference", leaps.SignalStart, leaps.SignalEnd
	case "", "twoYears":
		report.Mode = "twoYears"
		report.To = report.LatestSession
	case "latest":
		report.From, report.To = leaps.SignalStart, report.LatestSession
	case "custom":
		report.From, report.To = request.From, request.To
		if !leaps.ValidRange(report.From, report.To) || report.To > report.LatestSession {
			writeError(w, http.StatusBadRequest, "请选择有效的信号日期范围，结束日期须已收盘")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "请选择近两年、最新、参考或自定义区间")
		return
	}
	if len(request.Quotes) > 20 || (len(request.Quotes) > 0 && request.Options == nil) {
		writeError(w, http.StatusBadRequest, "每次最多比较 20 张合约，请填写共同报价参数")
		return
	}
	if request.Options != nil {
		if err := request.Options.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	report, err := s.buildLEAPSReport(r, request, report, now)
	if err != nil {
		log.Printf("read LEAPS daily data: %v", err)
		writeError(w, http.StatusInternalServerError, "读取本地行情失败")
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *service) buildLEAPSReport(r *http.Request, request leapsRequest, report leapsReport, now time.Time) (leapsReport, error) {
	cutoff := report.LatestSession
	if report.Mode == "reference" {
		cutoff = min(cutoff, leaps.ReferenceEnd)
	}
	days, err := market.ReadDays(r.Context(), s.db, cutoff)
	if err != nil {
		return report, err
	}

	// Reference SPY closes come only from the imported research dataset.
	latestSource := make(map[string]string)
	vixSource := make(map[string]string)
	for date, day := range days {
		if day.VIX != nil {
			vixSource[date] = "本地 CSV"
		}
		if day.Close != nil {
			latestSource[date] = "本地 CSV"
		}
	}
	var prices, vol market.Series
	if !request.LocalOnly && !request.Offline {
		prices, vol = quotes.Research(r.Context(), now, days, report.Mode == "reference")
		report.RecentStale, report.VIXStale = prices.Stale, vol.Stale
		for _, reading := range vol.Candles {
			day := days[reading.Date]
			if day.VIX == nil {
				day.Date, day.VIX = reading.Date, &reading.Close
				days[day.Date] = day
				vixSource[day.Date] = vol.Coverage.ByDate[day.Date].Source
				if day.Date >= leaps.ReferenceStart && day.Date <= leaps.ReferenceEnd {
					report.PublicVIX = true
				}
			}
		}
	}
	reference := leaps.Align(days, leaps.ReferenceStart, leaps.ReferenceEnd)
	report.ReferenceData = leapsDataCoverage(reference)
	mergeLEAPSCloses(days, latestSource, prices, report.LatestSession)
	// Imported and refreshed values take precedence. Never write the bundled data to a workspace.
	if !request.LocalOnly && report.Mode != "reference" {
		history, err := signalHistory()
		if err != nil {
			return report, err
		}
		for _, sample := range history {
			if sample.Date > report.LatestSession {
				continue
			}
			day := days[sample.Date]
			day.Date = sample.Date
			if day.Close == nil && sample.Close != nil {
				day.Close = sample.Close
				latestSource[day.Date] = "内置 SPY 日线"
			}
			if day.VIX == nil && sample.VIX != nil {
				vixSource[day.Date] = "内置 VIX 日线"
				day.VIX = sample.VIX
			}
			days[day.Date] = day
			report.BuiltinThrough = day.Date
		}
	}
	var first, last string
	for date := range latestSource {
		if first == "" || date < first {
			first = date
		}
		if date > last {
			last = date
		}
	}
	recent := leaps.Align(days, first, last)
	observed := leaps.Calculate(recent, report.Settings)
	if report.Mode == "twoYears" {
		if last != "" {
			report.To = last
		}
		end, _ := time.Parse(time.DateOnly, report.To)
		report.From = end.AddDate(-2, 0, 1).Format(time.DateOnly)
		// Warm up before cropping so early signals have a full lookback.
		for len(recent) > 0 && recent[0].Date < report.From {
			recent, observed = recent[1:], observed[1:]
		}
	}
	if len(observed) > 0 {
		report.Current = &observed[len(observed)-1]
		report.CurrentSource = latestSource[report.Current.Date]
	}
	if report.Current == nil {
		report.Conditions = leaps.Evaluate(leaps.Indicators{}, report.Settings)
	} else {
		report.Conditions = leaps.Evaluate(*report.Current, report.Settings)
	}
	for _, day := range observed {
		point := leapsPoint{Source: latestSource[day.Date], VIXSource: vixSource[day.Date], Stale: prices.Coverage.ByDate[day.Date].Stale, VIXStale: vol.Coverage.ByDate[day.Date].Stale, Date: day.Date, Close: day.Close, Trend: day.Trend}
		above := false
		for _, condition := range leaps.Evaluate(day, report.Settings) {
			if condition.Met != nil && *condition.Met {
				point.Signals = append(point.Signals, condition.Key)
				above = above || condition.Key == "above"
			}
		}
		for _, key := range point.Signals {
			if key == "drawdown" && day.Trend != nil {
				if above {
					point.Signals = append(point.Signals, "drawdownAbove")
				} else {
					point.Signals = append(point.Signals, "drawdownBelow")
				}
				break
			}
		}
		report.Series = append(report.Series, point)
	}

	if report.Mode == "reference" {
		report.Data = report.ReferenceData
		report.Groups = leaps.Backtest(leaps.Calculate(reference, report.Settings), report.Settings, report.From, report.To)
	} else {
		if report.Mode == "latest" && last != "" {
			report.To = last
		}
		report.Data = leapsDataCoverage(recent)
		report.Groups = leaps.BacktestAvailable(observed, report.Settings, report.From, report.To)
	}
	start, end := report.From, report.To
	switch report.Mode {
	case "reference":
		start, end = leaps.ReferenceStart, leaps.ReferenceEnd
	case "twoYears", "latest":
		end = report.LatestSession
	}
	report.SPYCoverage = signalSeriesCoverage(start, end, latestSource, prices)
	report.VIXCoverage = signalSeriesCoverage(start, end, vixSource, vol)
	report.CoverageGroup = "drawdownAbove"
	samples := report.Groups[1].Samples
	for _, group := range report.Groups {
		if group.Key == request.CoverageGroup {
			report.CoverageGroup, samples = group.Key, group.Samples
			break
		}
	}
	if request.Options != nil {
		for _, quote := range request.Quotes {
			report.Options = append(report.Options, leaps.AnalyzeOption(*request.Options, quote, samples))
		}
	}
	return report, nil
}

func mergeLEAPSCloses(days map[string]leaps.Day, sources map[string]string, prices market.Series, latest string) {
	for _, candle := range prices.Candles {
		if candle.Date > latest || !finite(candle.Close) || candle.Close <= 0 || !calendar.IsSession(candle.Date) {
			continue
		}
		day := days[candle.Date]
		if day.Close == nil {
			day.Date, day.Close = candle.Date, &candle.Close
			days[day.Date] = day
			sources[day.Date] = prices.Coverage.ByDate[day.Date].Source
		}
	}
}

func leapsDataCoverage(days []leaps.Day) leapsCoverage {
	var coverage leapsCoverage
	if len(days) == 0 {
		return coverage
	}
	coverage.From, coverage.To, coverage.Sessions = days[0].Date, days[len(days)-1].Date, len(days)
	for _, day := range days {
		if day.Close != nil {
			coverage.CloseCount++
			if coverage.FirstClose == "" {
				coverage.FirstClose = day.Date
			}
			coverage.LastClose = day.Date
		}
		if day.VIX != nil {
			coverage.VIXCount++
		}
	}
	return coverage
}

// Compact consecutive missing trading sessions without treating weekends,
// prefetch dates or imported fields as public failures.
func signalSeriesCoverage(from, to string, sources map[string]string, public market.Series) signalCoverage {
	out := signalCoverage{From: from, To: to, Gaps: []signalGap{}}
	missing := map[string]market.Gap{}
	for _, g := range public.Coverage.Gaps {
		missing[g.Date] = g
	}
	open := false
	for _, date := range calendar.Sessions(from, to) {
		if sources[date] != "" {
			out.Through = date
			open = false
			continue
		}
		g := missing[date]
		if g.Reason == "" {
			g.Reason = "no_data"
		}
		n := len(out.Gaps)
		if open && out.Gaps[n-1].Reason == g.Reason && out.Gaps[n-1].RetryAt == g.RetryAt {
			out.Gaps[n-1].To = date
		} else {
			out.Gaps = append(out.Gaps, signalGap{date, date, g.Reason, g.RetryAt})
		}
		open = true
	}
	return out
}
