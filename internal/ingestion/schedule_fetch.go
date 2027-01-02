package ingestion

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"
)

type flexResponseError struct {
	code  int
	cause error
}

func (e *flexResponseError) Error() string { return e.cause.Error() }
func (e *flexResponseError) Unwrap() error { return e.cause }
func flexError(code int) error             { return &flexResponseError{code, flexReason(code)} }

type outboundCheck struct{}
type requestPacer struct {
	sync.Mutex
	recent map[[32]byte][]time.Time
}

var flexPacer = requestPacer{recent: make(map[[32]byte][]time.Time)}

// Share generation quotas across manual, scheduled and backfill requests.
// Polling a reference does not consume another generation.
func (p *requestPacer) reserve(key [32]byte, now time.Time) time.Duration {
	p.Lock()
	defer p.Unlock()
	for k, times := range p.recent {
		for len(times) > 0 && now.Sub(times[0]) >= time.Minute {
			times = times[1:]
		}
		if len(times) == 0 {
			delete(p.recent, k)
		} else {
			p.recent[k] = times
		}
	}
	times := p.recent[key]
	var wait time.Duration
	if len(times) > 0 {
		wait = time.Second - now.Sub(times[len(times)-1])
	}
	if len(times) >= 10 {
		wait = max(wait, time.Minute-now.Sub(times[0]))
	}
	if wait > 0 {
		return wait
	}
	p.recent[key] = append(times, now)
	return 0
}

func waitForToken(ctx context.Context, token string) error {
	key := sha256.Sum256([]byte(token))
	for {
		delay := flexPacer.reserve(key, time.Now())
		if delay <= 0 {
			return ctx.Err()
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

const (
	waitingReport = "等待券商发布"
	waitingNet    = "网络暂时不可用"
	waitingRate   = "请求限频，稍后重试"
	invalidToken  = "连接凭据失效，请在管理连接中更新"
	invalidQuery  = "报表查询无效，请在管理连接中修复"
	changedScope  = "账户或查询范围变化，请重新验证并确认"
)

func classifyFlex(err error) string {
	var e *flexResponseError
	if errors.As(err, &e) {
		switch e.code {
		case 1003, 1004, 1005, 1006, 1007, 1008, 1019:
			return waitingReport
		case 1012, 1015:
			return invalidToken
		case 1014:
			return invalidQuery
		case 1018, 429:
			return waitingRate
		}
	}
	switch {
	case errors.Is(err, errFlexForbidden):
		return invalidToken
	case errors.Is(err, ErrFlexUnavailable):
		return waitingReport
	case errors.Is(err, errFlexScope):
		return changedScope
	default:
		return waitingNet
	}
}
