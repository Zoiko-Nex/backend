package idempotency

import (
	"context"
	"log/slog"
	"time"
)

// Pruner is implemented by durable stores that can delete idempotency keys
// older than a cutoff. The Postgres store per service implements this; the
// in-memory store used in tests does not need it.
//
// DeleteExpiredBefore removes COMPLETED keys created strictly before cutoff and
// returns the number of rows removed. LOCKED rows are left alone — an in-flight
// request still owns them.
type Pruner interface {
	DeleteExpiredBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

// Sweeper periodically prunes expired idempotency keys so the table does not
// grow unbounded. Keys only need to live long enough to catch client retries;
// after the retention window they are dead weight and are removed.
type Sweeper struct {
	pruner    Pruner
	retention time.Duration
	interval  time.Duration
	logger    *slog.Logger
}

// NewSweeper builds a Sweeper. retention is how long a completed key is kept
// (typically 24–72h — comfortably longer than any client retry window);
// interval is how often the sweep runs.
func NewSweeper(pruner Pruner, retention, interval time.Duration, logger *slog.Logger) *Sweeper {
	if logger == nil {
		logger = slog.Default()
	}
	return &Sweeper{pruner: pruner, retention: retention, interval: interval, logger: logger}
}

// Run blocks until ctx is cancelled, sweeping every interval. Start it in a
// goroutine from the service's main alongside the outbox relay.
func (s *Sweeper) Run(ctx context.Context) {
	// now is threaded through sweepOnce rather than read from the clock inside
	// so the loop stays deterministic and testable; the ticker supplies the tick.
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-ticker.C:
			s.sweepOnce(ctx, t)
		}
	}
}

func (s *Sweeper) sweepOnce(ctx context.Context, now time.Time) {
	cutoff := now.Add(-s.retention)
	n, err := s.pruner.DeleteExpiredBefore(ctx, cutoff)
	if err != nil {
		s.logger.Warn("idempotency sweep failed", "error", err, "cutoff", cutoff)
		return
	}
	if n > 0 {
		s.logger.Info("idempotency sweep pruned expired keys", "count", n, "cutoff", cutoff)
	}
}
