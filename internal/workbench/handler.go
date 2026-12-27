package workbench

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
)

// NewHandler recovers only the administrator's jobs, using the same service
// and report locks that will handle HTTP requests. The caller owns both pools.
func NewHandler(origin *url.URL, authDB, db *sql.DB, connect func(string) (*sql.DB, error)) (http.Handler, func(), error) {
	app := &service{db: db}
	if err := app.ingest().Recover(); err != nil {
		return nil, nil, fmt.Errorf("recover IBKR run history: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", app.handleAPI)
	mux.HandleFunc("/", serveApp)

	members := newMemberStore(connect)
	return &authServer{db: authDB, origin: origin, next: mux, members: members}, members.Close, nil
}
