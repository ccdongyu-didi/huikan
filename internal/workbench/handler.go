package workbench

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"

	"huikan/internal/ingestion"
)

func newAdminService(db *sql.DB) *service { return &service{db: db, intake: ingestion.NewAdmin(db)} }

// NewHandler recovers only the administrator's jobs, using the same service
// and report locks that will handle HTTP requests. The caller owns both pools.
func NewHandler(origin *url.URL, authDB, db, analyticsDB *sql.DB, connect func(string) (*sql.DB, error)) (http.Handler, func(), error) {
	return newHandler(origin, authDB, db, analyticsDB, connect, nil)
}

func newHandler(origin *url.URL, authDB, db, analyticsDB *sql.DB, connect func(string) (*sql.DB, error), fetch ingestion.FlexReportFetcher) (http.Handler, func(), error) {
	app := newAdminService(db)
	app.ingest().FetchReport = fetch
	if err := app.ingest().Recover(); err != nil {
		return nil, nil, fmt.Errorf("recover IBKR run history: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", app.handleAPI)
	mux.HandleFunc("/", serveApp)

	members := memberServices(connect, fetch)
	usage := newUsage(analyticsDB)
	ctx, cancel := context.WithCancel(context.Background())
	if usage != nil {
		go usage.store.Maintain(ctx)
	}
	server := &authServer{db: authDB, origin: origin, next: mux, members: members, usage: usage}
	go server.guestAgents.maintain(ctx)
	return server, func() { cancel(); members.Close() }, nil
}
