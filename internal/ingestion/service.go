package ingestion

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sync"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ledger"
)

// Service owns the import locks and background jobs of one workspace.
type Service struct {
	BeginReview func(context.Context, *sql.Tx) (*TradeChanges, error)
	// Optional broker adapter, set by the workspace factory before publication.
	FetchReport          FlexReportFetcher
	flex                 flexConnection
	db                   *sql.DB
	navBackfillMu        sync.Mutex
	navBackfillRunning   bool
	tradeBackfillMu      sync.Mutex
	tradeBackfillRunning bool
	refreshMu            sync.Mutex
	refreshRunning       bool
	ibkrReportRunning    sync.Map
}

type TradeChanges = ledger.ImportChanges

// Trade and snapshot writers serialize with suggestion acceptance. A missing
// binding must fail the batch, never acknowledge a partially reconciled import.
func (s *Service) startReview(ctx context.Context, tx *sql.Tx, kind string) (*TradeChanges, error) {
	if kind != "trades" && kind != "positions" {
		return nil, nil
	}
	if s.BeginReview == nil {
		return nil, errors.New("未装配交易复盘事务")
	}
	return s.BeginReview(ctx, tx)
}
func finishReview(batch *TradeChanges) error {
	if batch == nil {
		return nil
	}
	return batch.Finish()
}

func New(db *sql.DB) *Service { return &Service{db: db} }

// Keep errors.Is useful to callers without formatting a transport URL into
// diagnostics, HTTP responses or persisted jobs.
type flexRequestError struct{ cause error }

func (e flexRequestError) Error() string {
	return "IBKR 报表请求失败，请核对连接或稍后重试"
}
func (e flexRequestError) Unwrap() error { return e.cause }

func (s *Service) fetcher(fetch FlexReportFetcher, incremental bool) FlexReportFetcher {
	if fetch == nil {
		fetch = s.FetchReport
	}
	if fetch != nil {
		// A transport error can contain the request URL, including credentials.
		return func(ctx context.Context, cfg FlexCredentials, from, to time.Time) ([]byte, error) {
			data, err := fetch(ctx, cfg, from, to)
			if err == nil {
				return data, nil
			}
			for _, reason := range []error{ErrFlexUnavailable, errFlexForbidden, errFlexTemporary, context.DeadlineExceeded, context.Canceled} {
				if errors.Is(err, reason) {
					return nil, reason
				}
			}
			return nil, flexRequestError{cause: err}
		}
	}
	if incremental {
		return downloadIncrementalFlexReport
	}
	return downloadFlexReport
}

func (s *Service) RefreshRunning() bool {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	return s.refreshRunning
}

func finite(v float64) bool          { return !math.IsInf(v, 0) && !math.IsNaN(v) }
func latestCompletedSession() string { return calendar.CompletedSession(time.Now()) }

// Recover closes interrupted direct runs before resuming checkpointed jobs at startup.
func (s *Service) Recover() error {
	if s.flex.binding != adminBinding {
		return errFlexDenied
	}
	if err := s.CloseInterruptedIBKRDirectRuns(); err != nil {
		return err
	}
	if err := pauseScheduledAttempts(context.Background(), s.db, RunRef{}); err != nil {
		return err
	}
	s.resumeNAVBackfill()
	s.resumeTradeBackfill()
	s.resumeIBKRRefresh()
	return nil
}
