// Package agent owns conversation state, authorized tool execution and evidence.
package agent

import (
	"context"
	"database/sql"
	"encoding/json"

	"huikan/internal/model"
	"huikan/internal/query"
)

// Model proposes answers or tool calls. Only the agent validates and executes them.
type Model interface {
	Round(context.Context, []model.Message, []any) (model.Message, error)
}

type Options struct {
	LocalOnly, PMCC, Import bool
	Review                  func(context.Context, []ReviewSample) (string, error)
	Model                   Model
}

type Service struct {
	db      *sql.DB
	owner   int64
	queries query.Service
	options Options
}

// New binds a service to the authenticated user and the already selected workspace.
func New(db *sql.DB, owner int64, options Options) *Service {
	if options.LocalOnly {
		options.Model = nil
	}
	return &Service{db: db, owner: owner, queries: query.New(db), options: options}
}

type Input struct {
	filters                                                              optionFilters
	ticker                                                               string
	period                                                               period
	Charts                                                               []ChartItem
	Position                                                             int
	Target                                                               string
	intent                                                               intent
	decision                                                             *decision
	Scope                                                                *Scope
	Op, Question, Answer, Kind, Body, Account, Currency, Selected, Today string
	Thread, ID                                                           int64
	Consent                                                              bool
	Page                                                                 json.RawMessage
}
type Item struct {
	Usage      string
	ID         int64
	Kind, Body string
}
type Turn struct {
	ID               int64
	Question, Answer string
	Charts           []ChartItem
}
type SavedTurn struct{ Thread, ID int64 }
