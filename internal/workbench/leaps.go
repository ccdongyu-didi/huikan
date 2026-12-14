package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"huikan/internal/leaps"
)

const leapsSchema = `
	CREATE TABLE IF NOT EXISTS leaps_daily (
		date TEXT PRIMARY KEY NOT NULL,
		close REAL CHECK (close > 0),
		vix REAL CHECK (vix > 0)
	)`

type leapsRequest struct {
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
	Date    string   `json:"date"`
	Close   *float64 `json:"close,omitempty"`
	Trend   *float64 `json:"trend,omitempty"`
	Signals []string `json:"signals,omitempty"`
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

type leapsReport struct {
	Defaults      leaps.Settings       `json:"defaults"`
	Settings      leaps.Settings       `json:"settings"`
	Mode          string               `json:"mode"`
	From          string               `json:"from"`
	To            string               `json:"to"`
	LatestSession string               `json:"latestSession"`
	Current       *leaps.Indicators    `json:"current,omitempty"`
	CurrentSource string               `json:"currentSource"`
	RecentStale   bool                 `json:"recentStale"`
	VIXStale      bool                 `json:"vixStale"`
	Conditions    []leaps.Condition    `json:"conditions"`
	Series        []leapsPoint         `json:"series"`
	Groups        []leaps.Group        `json:"groups"`
	Data          leapsCoverage        `json:"data"`
	ReferenceData leapsCoverage        `json:"referenceData"`
	PublicVIX     bool                 `json:"publicVix"`
	CoverageGroup string               `json:"coverageGroup"`
	Options       []leaps.OptionResult `json:"options"`
}

func (s *service) readLEAPSDays(ctx context.Context, latest string) (map[string]leaps.Day, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT date, close, vix FROM leaps_daily WHERE date <= ?", latest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	days := make(map[string]leaps.Day)
	for rows.Next() {
		var day leaps.Day
		if err := rows.Scan(&day.Date, &day.Close, &day.VIX); err != nil {
			return nil, err
		}
		days[day.Date] = day
	}
	return days, rows.Err()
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
	days, err := leaps.ReadCSV(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	latest := leaps.CompletedSession(time.Now())
	for _, day := range days {
		if day.Date > latest {
			writeError(w, http.StatusBadRequest, "CSV 含尚未收盘的日期 "+day.Date)
			return
		}
	}
	if err := s.saveLEAPSDays(ctx, days); err != nil {
		log.Printf("save LEAPS daily data: %v", err)
		writeError(w, http.StatusInternalServerError, "保存行情失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"rows": len(days)})
}

func (s *service) saveLEAPSDays(ctx context.Context, days []leaps.Day) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statement, err := tx.PrepareContext(ctx, `INSERT INTO leaps_daily(date, close, vix) VALUES(?, ?, ?)
		ON CONFLICT(date) DO UPDATE SET close = COALESCE(excluded.close, leaps_daily.close),
			vix = COALESCE(excluded.vix, leaps_daily.vix)`)
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, day := range days {
		if _, err := statement.ExecContext(ctx, day.Date, day.Close, day.VIX); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *service) handleLEAPSResearch(w http.ResponseWriter, r *http.Request) {
	var request leapsRequest
	switch r.Method {
	case http.MethodGet:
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
	report := leapsReport{
		Defaults: leaps.Defaults(), Settings: leaps.Defaults(), Series: []leapsPoint{},
		Mode: request.Mode, LatestSession: leaps.CompletedSession(time.Now()),
	}
	if request.Settings != nil {
		report.Settings = *request.Settings
	}
	if err := report.Settings.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch report.Mode {
	case "", "reference":
		report.Mode, report.From, report.To = "reference", leaps.SignalStart, leaps.SignalEnd
	case "latest":
		report.From, report.To = leaps.SignalStart, report.LatestSession
	case "custom":
		report.From, report.To = request.From, request.To
		if !leaps.ValidRange(report.From, report.To) || report.To > report.LatestSession {
			writeError(w, http.StatusBadRequest, "请选择有效的信号日期范围，结束日期须已收盘")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "请选择最新、参考或自定义区间")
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
	days, err := s.readLEAPSDays(r.Context(), report.LatestSession)
	if err != nil {
		log.Printf("read LEAPS daily data: %v", err)
		writeError(w, http.StatusInternalServerError, "读取本地行情失败")
		return
	}

	// Reference SPY closes come only from the imported research dataset.
	latestSource := make(map[string]string)
	for date, day := range days {
		if day.Close != nil {
			latestSource[date] = "本地 CSV"
		}
	}
	var candles []spyCandle
	if !request.LocalOnly {
		var readings map[string]marketReading
		readings, _, _, candles, report.RecentStale = loadMarketSnapshot(r)
		vix := readings["vix"]
		report.VIXStale = vix.Stale
		for _, reading := range vix.history {
			if reading.AsOf > report.LatestSession {
				continue
			}
			day := days[reading.AsOf]
			if day.VIX == nil {
				day.Date, day.VIX = reading.AsOf, &reading.Value
				days[day.Date] = day
				if day.Date >= leaps.ReferenceStart && day.Date <= leaps.ReferenceEnd {
					report.PublicVIX = true
				}
			}
		}
	}
	reference := leaps.Align(days, leaps.ReferenceStart, leaps.ReferenceEnd)
	report.ReferenceData = leapsDataCoverage(reference)
	for _, candle := range candles {
		if candle.Date > report.LatestSession || !finite(candle.Close) || candle.Close <= 0 || !leaps.IsSession(candle.Date) {
			continue
		}
		day := days[candle.Date]
		if day.Close == nil {
			day.Date, day.Close = candle.Date, &candle.Close
			days[day.Date] = day
			latestSource[day.Date] = candleSource("SPY")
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
		point := leapsPoint{Date: day.Date, Close: day.Close, Trend: day.Trend}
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
	writeJSON(w, http.StatusOK, report)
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
