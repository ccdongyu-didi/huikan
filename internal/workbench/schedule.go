package workbench

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"

	authpolicy "huikan/internal/identity"
	"huikan/internal/ingestion"
)

const schedulePath = "/api/ibkr/schedule"

type scheduleGate struct {
	sync.Mutex
	active bool
	cancel context.CancelFunc
}

func (g *scheduleGate) stop() {
	if g.cancel != nil {
		g.cancel()
	}
}

type scheduler struct {
	server  *authServer
	admin   *service
	gates   sync.Map
	workers sync.WaitGroup
	slots   chan struct{}
	now     func() time.Time
	epoch   string
	wake    chan time.Time
}

func (h *scheduler) gate(id int64) *scheduleGate {
	v, _ := h.gates.LoadOrStore(id, &scheduleGate{})
	return v.(*scheduleGate)
}

var scheduleBody = regexp.MustCompile(`^\s*\{\s*"enabled"\s*:\s*(true|false)\s*\}\s*$`)

func (h *scheduler) settings(w http.ResponseWriter, r *http.Request, s *ingestion.Service, u identity) {
	if u.Demo || u.Guest || u.Change || !u.Available {
		writeError(w, 403, "当前空间不支持自动同步")
		return
	}
	var edit *ingestion.ScheduleEdit
	if r.Method == "PUT" {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256))
		m := scheduleBody.FindSubmatch(raw)
		if err != nil || m == nil || len(r.Header.Values("X-Schedule-Revision")) != 1 || r.Header.Get("X-Schedule-Revision") == "" {
			writeError(w, 400, "请提供开关和当前授权版本")
			return
		}
		edit = &ingestion.ScheduleEdit{Enabled: string(m[1]) == "true", Revision: r.Header.Get("X-Schedule-Revision"), FlexRevision: r.Header.Get("X-Flex-Revision")}
		if edit.Enabled && (len(r.Header.Values("X-Flex-Revision")) != 1 || edit.FlexRevision == "") {
			writeError(w, 400, "请提供当前连接版本")
			return
		}
	} else if r.Method != "GET" {
		writeError(w, 405, "仅支持 GET 和 PUT")
		return
	} else if r.ContentLength != 0 {
		writeError(w, 400, "请勿传入参数")
		return
	}
	ctx := r.Context()
	store := h.server.identities()
	gate := h.gate(u.ID)
	gate.Lock()
	defer gate.Unlock()
	load := func(change *ingestion.ScheduleEdit) (ingestion.ScheduleStatus, error) {
		g, err := store.ScheduleFor(ctx, u)
		if err != nil {
			return ingestion.ScheduleStatus{}, err
		}
		idx := ingestion.ScheduleIndex{ID: g.ID, Revision: g.Revision, Space: g.Space() + "/" + h.epoch, Due: g.Due}
		return s.ScheduleSettings(ctx, idx, change, h.now(), func(id string) error {
			due := int64(0)
			if id != "" {
				due = h.now().Unix()
			}
			if err := store.ChangeSchedule(ctx, g, id, due); err != nil {
				return err
			}
			gate.stop()
			return nil
		})
	}
	status, err := load(edit)
	if edit != nil && err == nil {
		status, err = load(nil)
	}
	switch {
	case err == nil:
		writeJSON(w, 200, status)
	case errors.Is(err, authpolicy.ErrScheduleChanged), errors.Is(err, ingestion.ErrScheduleRevision):
		writeError(w, 409, "授权范围或连接已变化，请刷新后重新确认")
	case errors.Is(err, ingestion.ErrScheduleMissing):
		writeError(w, 400, err.Error())
	default:
		writeError(w, 503, "暂时无法读写自动同步设置，请刷新核对")
	}
}

type schedulerKey struct{}

func (h *scheduler) scan(ctx context.Context) {
	store := h.server.identities()
	now := h.now()
	due, err := store.DueSchedules(ctx, now)
	if err != nil {
		return
	}
	for _, g := range due {
		select {
		case h.slots <- struct{}{}:
		default:
			return
		}
		gate := h.gate(g.Owner)
		if !gate.TryLock() {
			<-h.slots
			continue
		}
		lease := now.Add(5 * time.Minute).Unix()
		if gate.active || store.MoveSchedule(ctx, g, lease) != nil {
			gate.Unlock()
			<-h.slots
			continue
		}
		g.Due = lease
		task, cancel := context.WithCancel(ctx)
		gate.active = true
		gate.cancel = cancel
		gate.Unlock()
		h.workers.Add(1)
		go func(g authpolicy.Schedule) {
			defer h.workers.Done()
			defer func() {
				cancel()
				gate.Lock()
				gate.active = false
				gate.cancel = nil
				gate.Unlock()
				<-h.slots
			}()
			if store.CheckSchedule(task, g) != nil {
				return
			}
			svc := h.admin
			if !g.Administrator() {
				var err error
				svc, err = h.server.members.OpenScheduled(g)
				if err != nil {
					return
				}
			}
			guard := func(fn func() error) error {
				gate.Lock()
				defer gate.Unlock()
				if task.Err() != nil {
					return task.Err()
				}
				if err := store.CheckSchedule(task, g); err != nil {
					return err
				}
				return fn()
			}
			next, err := svc.ingest().RunSchedule(task, g.ID, h.now, guard)
			if task.Err() != nil {
				return
			}
			if errors.Is(err, ingestion.ErrScheduleRevoked) {
				_ = store.ClearSchedule(task, g)
				return
			}
			if err != nil {
				next = h.now().Add(time.Minute)
			}
			if store.MoveSchedule(task, g, next.Unix()) == nil && next.Before(h.now().Add(time.Minute)) {
				select {
				case h.wake <- next:
				default:
				}
			}
		}(g)
	}
}

func (h *scheduler) loop(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	// Retain every short retry deadline, including those of other spaces
	// that fall between the earliest wake-up and the next periodic scan.
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	timer := time.NewTimer(time.Minute)
	timer.Stop()
	defer timer.Stop()
	var deadlines []time.Time
	reset := func() {
		if len(deadlines) > 0 {
			soonest := deadlines[0]
			for _, d := range deadlines[1:] {
				if d.Before(soonest) {
					soonest = d
				}
			}
			timer.Reset(max(time.Until(soonest), time.Second))
		}
	}
	for {
		select {
		case <-ctx.Done():
			h.workers.Wait()
			return
		case earlier := <-h.wake:
			deadlines = append(deadlines, earlier)
			reset()
		case <-ticker.C:
			h.scan(ctx)
		case <-timer.C:
			now := time.Now()
			pending := deadlines[:0]
			for _, d := range deadlines {
				if d.After(now) {
					pending = append(pending, d)
				}
			}
			deadlines = pending
			reset()
			h.scan(ctx)
		}
	}
}
