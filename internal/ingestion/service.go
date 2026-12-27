package ingestion

import (
	"database/sql"
	"math"
	"sync"
	"time"

	"huikan/internal/calendar"
)

// Service owns the import locks and background jobs of one workspace.
type Service struct {
	db                   *sql.DB
	navBackfillMu        sync.Mutex
	navBackfillRunning   bool
	tradeBackfillMu      sync.Mutex
	tradeBackfillRunning bool
	tradeRefreshRunning  bool
	navRefreshRunning    bool
	refreshMu            sync.Mutex
	refreshRunning       bool
	ibkrReportRunning    sync.Map
}

func New(db *sql.DB) *Service { return &Service{db: db} }

func (s *Service) RefreshRunning() bool {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	return s.refreshRunning
}

func finite(v float64) bool          { return !math.IsInf(v, 0) && !math.IsNaN(v) }
func latestCompletedSession() string { return calendar.CompletedSession(time.Now()) }

// Recover closes interrupted direct runs before resuming checkpointed jobs at startup.
func (s *Service) Recover() error {
	if err := s.CloseInterruptedIBKRDirectRuns(); err != nil {
		return err
	}
	s.resumeNAVBackfill()
	s.resumeTradeBackfill()
	s.resumeIBKRRefresh()
	return nil
}
