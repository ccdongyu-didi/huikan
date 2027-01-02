package workbench

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"huikan/internal/ingestion"
	"huikan/internal/market"
	"huikan/internal/review"
)

func initializeReview(db *sql.DB) error {
	ctx := context.Background()
	if err := review.Initialize(ctx, db, ingestion.IndexReviewBatch); err != nil {
		return err
	}
	return (&service{db: db}).trading().InitializeAutomatic(ctx)
}

func newAdminService(db *sql.DB) *service { return &service{db: db, intake: ingestion.NewAdmin(db)} }

// NewHandler restores manual admin jobs and runs only opted-in schedules.
// The caller owns both pools and must invoke the returned shutdown function.
func NewHandler(origin *url.URL, authDB, db, analyticsDB *sql.DB, connect func(string) (*sql.DB, error)) (http.Handler, func(), error) {
	return newHandler(origin, authDB, db, analyticsDB, connect, nil)
}

func newHandler(origin *url.URL, authDB, db, analyticsDB *sql.DB, connect func(string) (*sql.DB, error), fetch ingestion.FlexReportFetcher) (http.Handler, func(), error) {
	return ScheduledHandler(origin, authDB, db, analyticsDB, nil, connect, nil, fetch, "")
}
func ScheduledHandler(origin *url.URL, authDB, db, analyticsDB, marketDB *sql.DB, connect, existing func(string) (*sql.DB, error), fetch ingestion.FlexReportFetcher, epoch string) (http.Handler, func(), error) {
	if err := initializeReview(db); err != nil {
		return nil, nil, fmt.Errorf("初始化管理员复盘数据: %w", err)
	}
	app := newAdminService(db)
	app.ingest().FetchReport = fetch
	if err := app.ingest().Recover(); err != nil {
		return nil, nil, fmt.Errorf("recover IBKR run history: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", app.handleAPI)
	mux.HandleFunc("/", serveApp)

	app.history = market.NewHistory(quotes, marketDB)
	members := memberServices(connect, fetch, app.history)
	usage := newUsage(analyticsDB)
	ctx, cancel := context.WithCancel(context.Background())
	if usage != nil {
		go usage.store.Maintain(ctx)
	}
	server := &authServer{db: authDB, origin: origin, next: mux, members: members, usage: usage}
	members.Existing = existing
	server.schedule = &scheduler{server: server, admin: app, now: time.Now, slots: make(chan struct{}, 4), epoch: epoch}
	if fetch == nil {
		server.schedule.wake = make(chan time.Time, 8)
	}
	done := make(chan struct{})
	if authDB != nil {
		server.schedule.scan(ctx)
		go server.schedule.loop(ctx, done)
	} else {
		close(done)
	}
	go server.guestAgents.maintain(ctx)
	marketDone := make(chan struct{})
	if marketDB != nil {
		go func() {
			defer close(marketDone)
			app.history.Maintain(ctx)
		}()
	} else {
		close(marketDone)
	}
	return server, func() { cancel(); <-marketDone; <-done; members.Close() }, nil
}
