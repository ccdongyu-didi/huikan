package workbench

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
)

// NewHandler recovers only the administrator's jobs, using the same service
// and report locks that will handle HTTP requests. The caller owns both pools.
func NewHandler(origin *url.URL, authDB, db, analyticsDB *sql.DB, connect func(string) (*sql.DB, error)) (http.Handler, func(), error) {
	app := &service{db: db}
	if err := app.ingest().Recover(); err != nil {
		return nil, nil, fmt.Errorf("recover IBKR run history: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", app.handleAPI)
	mux.HandleFunc("/", serveApp)

	members := newMemberStore(connect)
	usage := newUsage(analyticsDB)
	ctx, cancel := context.WithCancel(context.Background())
	if usage != nil {
		go usage.store.Maintain(ctx)
	}
	server := &authServer{db: authDB, origin: origin, next: mux, members: members, usage: usage}
	go server.guestAgents.maintain(ctx)
	return server, func() { cancel(); members.Close() }, nil
}
