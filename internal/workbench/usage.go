package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"huikan/internal/guestanalytics"
)

// This limiter is separate from login and stores neither IPs nor user identities.
type usageAPI struct {
	store    guestanalytics.Store
	mu       sync.Mutex
	minute   int64
	requests int
	byVisit  map[string]int
	writes   chan struct{}
	reads    chan struct{}
}

func newUsage(db *sql.DB) *usageAPI {
	if db == nil {
		return nil
	}
	return &usageAPI{store: guestanalytics.Store{DB: db}, writes: make(chan struct{}, 4), reads: make(chan struct{}, 1)}
}
func (u *usageAPI) allow(id string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if minute := time.Now().Unix() / 60; minute != u.minute {
		u.minute = minute
		u.requests = 0
		u.byVisit = make(map[string]int)
	}
	if id == "" {
		u.requests++
		return u.requests <= 600
	}
	u.byVisit[id]++
	return u.byVisit[id] <= 60
}
func (u *usageAPI) ingest(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		methodNotAllowed(w, "POST")
		return
	}
	if u == nil {
		writeError(w, 503, "统计暂不可用")
		return
	}
	select {
	case u.writes <- struct{}{}:
		defer func() { <-u.writes }()
	default:
		writeError(w, 429, "请稍后再试")
		return
	}
	if !u.allow("") {
		writeError(w, 429, "请稍后再试")
		return
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" || r.URL.RawQuery != "" {
		writeError(w, 400, "仅支持 JSON 事件")
		return
	}
	var b guestanalytics.Batch
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil || dec.Decode(&struct{}{}) != io.EOF || !b.ValidIDs() {
		writeError(w, 400, "无效的使用记录")
		return
	}
	if !u.allow(b.ID) {
		writeError(w, 429, "请稍后再试")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := u.store.Record(ctx, time.Now(), b); err != nil {
		if errors.Is(err, guestanalytics.ErrInvalid) {
			writeError(w, 400, err.Error())
			return
		}
		writeError(w, 503, "统计暂不可用")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (u *usageAPI) query(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		methodNotAllowed(w, "GET")
		return
	}
	if u == nil {
		writeError(w, 503, "统计暂不可用")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	select {
	case u.reads <- struct{}{}:
		defer func() { <-u.reads }()
	case <-ctx.Done():
		writeError(w, 503, "统计查询繁忙，请重试")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/admin/usage/")
	var result any
	var err error
	switch {
	case path == "visits" || path == "overview":
		q := r.URL.Query()
		f := guestanalytics.Filter{Days: 7, Depth: q.Get("depth"), Device: q.Get("device"), Source: q.Get("source"), Feature: q.Get("feature")}
		if q.Has("visitor") {
			f.Visitor = q.Get("visitor")
			if len(q["visitor"]) != 1 || !guestanalytics.Key.MatchString(f.Visitor) {
				writeError(w, 400, "游客编号无效")
				return
			}
		}
		if q.Has("days") {
			f.Days, _ = strconv.Atoi(q.Get("days"))
		}
		if q.Has("offset") {
			f.Offset, err = strconv.Atoi(q.Get("offset"))
			if err != nil {
				writeError(w, 400, "分页参数无效")
				return
			}
		}
		report, e := u.store.List(ctx, time.Now(), f)
		if path == "overview" {
			report.Visits = nil
		}
		result, err = report, e
	case strings.HasPrefix(path, "visits/"):
		result, err = u.store.Detail(ctx, strings.TrimPrefix(path, "visits/"), time.Now())
	default:
		http.NotFound(w, r)
		return
	}
	switch err {
	case nil:
		writeJSON(w, 200, result)
	case guestanalytics.ErrInvalid, guestanalytics.ErrRange:
		writeError(w, 400, err.Error())
	case sql.ErrNoRows:
		writeError(w, 404, "访问不存在或记录已过期")
	default:
		writeError(w, 503, "统计暂不可用，请稍后再试")
	}
}
