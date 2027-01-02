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
	Transactions              TradeReader
	LocalOnly, PMCC, Import   bool
	PersonalImport, Simulated bool
	ModelSlots                chan struct{}
	Review                    func(context.Context, []ReviewSample) (string, error)
	Model                     Model
}

// Conversation storage is selected separately from the read-only trading queries.
// A guest never has a SQL conversation owner, even in the shared sample database.
type conversation interface {
	OwnsThread(context.Context, int64) bool
	SavedScope(context.Context, int64) (*Scope, error)
	History(context.Context, int64, int) ([]Turn, error)
	items(context.Context, bool) ([]Item, error)
	changeMemory(context.Context, Input) error
	appendTurn(context.Context, Input) (SavedTurn, error)
	savedCards(context.Context, int64, int64) (savedAgentCards, string, error)
}

type Service struct {
	conversation
	db      *sql.DB
	queries query.Service
	options Options
}

// New binds a service to the authenticated user and the already selected workspace.
func New(db *sql.DB, owner int64, options Options) *Service {
	return newService(db, &storedConversation{db: db, owner: owner}, options)
}

func newService(db *sql.DB, store conversation, options Options) *Service {
	if options.LocalOnly {
		options.Model = nil
	}
	return &Service{db: db, conversation: store, queries: query.New(db), options: options}
}

type Input struct {
	SelectedRefs                                                         []string `json:",omitempty"`
	Proof                                                                string   `json:",omitempty"`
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
