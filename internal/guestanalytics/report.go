package guestanalytics

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"
)

type Visit struct {
	Key     string  `json:"key"`
	Source  string  `json:"source"`
	Device  string  `json:"device"`
	Start   int64   `json:"start"`
	Last    int64   `json:"last"`
	Active  int64   `json:"active"`
	Pages   int     `json:"pages"`
	Actions int     `json:"actions"`
	Latest  string  `json:"latest"`
	Depth   string  `json:"depth"`
	Login   bool    `json:"login"`
	Gap     bool    `json:"gap"`
	Events  []Event `json:"events,omitempty"`
}

type Filter struct {
	Days                           int
	Offset                         int
	Source, Device, Depth, Feature string
}

type Daily struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
}
type Report struct {
	Total    int            `json:"total"`
	Deep     int            `json:"deep"`
	Login    int            `json:"login"`
	Active   int64          `json:"active"`
	Daily    []Daily        `json:"daily"`
	Features map[string]int `json:"features"`
	Review   [3]int         `json:"review"`
	Risk     [3]int         `json:"risk"`
	Visits   []Visit        `json:"visits,omitempty"`
}

type session struct {
	Visit
	seen         map[string]bool
	seq, n       int
	review, risk int
	deep         bool
	pageSet      map[string]bool
}

func (v *session) add(e Event, details bool) {
	if e.Seq != v.seq+1 {
		v.Gap = true
	}
	v.seq = e.Seq
	v.n++
	v.Active = max(v.Active, e.Active)
	if e.Code == "tick" {
		return
	}
	if details {
		v.Events = append(v.Events, e)
	}
	if v.Start == 0 {
		v.Start = e.At
	}
	v.Last = e.At
	v.Latest = e.Code
	f := features[e.Code]
	v.seen[f] = true
	switch e.Code {
	case "journal", "overview", "trades", "risk", "spy", "calendar", "leaps":
		v.Pages++
		v.pageSet[f] = true
	default:
		v.Actions++
	}
	switch e.Code {
	case "login":
		v.Login = true
	case "chain", "adjust", "scenario":
		v.deep = true
	}
	if v.review < 3 && e.Code == [3]string{"trades", "spy", "chain"}[v.review] {
		v.review++
	}
	if v.risk < 3 && e.Code == [3]string{"risk", "size", "adjust"}[v.risk] {
		v.risk++
	}
}

func (v *session) finish() {
	v.Depth = "browse"
	if len(v.pageSet) >= 3 || v.deep {
		v.Depth = "deep"
	} else if v.Pages == 1 && v.Actions == 0 && v.Active < 15000 {
		v.Depth = "quick"
	}
}

func (r *Report) include(v *session, f Filter, start time.Time) {
	if v.Start == 0 || f.Feature != "" && !v.seen[f.Feature] || f.Source != "" && v.Source != f.Source ||
		f.Device != "" && v.Device != f.Device || f.Depth != "" && v.Depth != f.Depth {
		return
	}
	r.Total++
	r.Active += v.Active
	if v.Login {
		r.Login++
	}
	if v.Depth == "deep" {
		r.Deep++
	}
	r.Daily[(v.Start-start.UnixMilli())/86400000].Count++
	for k := range v.seen {
		if k != "login" {
			r.Features[k]++
		}
	}
	for i := 0; i < v.review; i++ {
		r.Review[i]++
	}
	for i := 0; i < v.risk; i++ {
		r.Risk[i]++
	}
	r.Visits = append(r.Visits, v.Visit)
}

// Group a bounded date range in one pass. Only the selected visit exposes its events.
func scan(rows *sql.Rows, details bool, emit func(*session)) error {
	defer rows.Close()
	var v *session
	for rows.Next() {
		var key, source, device string
		var e Event
		if err := rows.Scan(&key, &source, &device, &e.Seq, &e.At, &e.Active, &e.Code); err != nil {
			return err
		}
		if v == nil || key != v.Key {
			if v != nil {
				v.finish()
				emit(v)
			}
			v = &session{Visit: Visit{Key: key, Device: device, Source: source}, seen: map[string]bool{}, pageSet: map[string]bool{}}
		}
		v.add(e, details)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if v != nil {
		v.finish()
		emit(v)
	}
	return nil
}

const columns = "SELECT visit_key,source_code,device,seq,occurred_ms,active_ms,action_code FROM guest_events "

var ErrRange = errors.New("记录过多，请缩短查询范围")

func (s Store) List(ctx context.Context, now time.Time, f Filter) (Report, error) {
	r := Report{Features: map[string]int{}}
	if f.Days != 1 && f.Days != 7 && f.Days != 30 || f.Offset < 0 {
		return r, ErrInvalid
	}
	end := day(now).AddDate(0, 0, 1)
	start := end.AddDate(0, 0, -f.Days)
	for i := 0; i < f.Days; i++ {
		r.Daily = append(r.Daily, Daily{Date: start.AddDate(0, 0, i).Format("2006-01-02")})
	}
	rows, err := s.DB.QueryContext(ctx, columns+"WHERE occurred_ms>=? AND occurred_ms<? ORDER BY visit_key,seq LIMIT 500001", start.UnixMilli(), end.UnixMilli())
	if err != nil {
		return r, err
	}
	count := 0
	err = scan(rows, false, func(v *session) {
		count += v.n
		r.include(v, f, start)
	})
	if err != nil {
		return Report{}, err
	}
	if count > 500000 {
		return Report{}, ErrRange
	}
	sort.Slice(r.Visits, func(i, j int) bool {
		a, b := r.Visits[i], r.Visits[j]
		if a.Last == b.Last {
			return a.Key > b.Key
		}
		return a.Last > b.Last
	})
	first := min(f.Offset, len(r.Visits))
	r.Visits = r.Visits[first:min(first+20, len(r.Visits))]
	return r, nil
}
func (s Store) Detail(ctx context.Context, key string, now time.Time) (Visit, error) {
	var v Visit
	if !Key.MatchString(key) {
		return v, ErrInvalid
	}
	rows, err := s.DB.QueryContext(ctx, columns+"WHERE visit_key=? AND occurred_ms>=? ORDER BY seq", key, day(now).AddDate(0, 0, -89).UnixMilli())
	if err != nil {
		return v, err
	}
	err = scan(rows, true, func(s *session) { v = s.Visit })
	if err == nil && v.Start == 0 {
		return v, sql.ErrNoRows
	}
	return v, err
}
