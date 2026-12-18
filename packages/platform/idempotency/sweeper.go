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
	} else if n > 0 {
		s.logger.Info("idempotency sweep pruned expired keys", "count", n, "cutoff", cutoff)
	}
	// Reported whether or not pruning worked: a failing prune must not also
	// silence the keys that need a person.
	s.reportStaleLocks(ctx, now)
}

// StaleLockAlert is the alert attribute on every stale-lock report, so a
// log-based alert rule can match it without parsing the message.
const StaleLockAlert = "IDEMPOTENCY_OUTCOME_UNKNOWN"

// staleLockReportLimit bounds one sweep's report; the rest appear next sweep.
const staleLockReportLimit = 100

// reportStaleLocks raises every key left LOCKED by an interrupted request as a
// P1 error, so an operator reconciles it. The key is not released: the request
// may have committed its effect, and running it again could apply it twice. A
// retry with the key is answered IDEMPOTENCY_OUTCOME_UNKNOWN meanwhile.
//
// Each report repeats every sweep until the key is reconciled. A failure to
// check is itself an error: it leaves interrupted requests unreported.
func (s *Sweeper) reportStaleLocks(ctx context.Context, now time.Time) {
	lister, ok := s.pruner.(StaleLockLister)
	if !ok {
		return
	}
	stale, err := lister.ListStaleLocks(ctx, now.Add(-StaleLockAfter), staleLockReportLimit)
	if err != nil {
		s.logger.Error("idempotency stale-lock check failed; interrupted requests may be unreported",
			"severity", "P1", "alert", StaleLockAlert, "error", err)
		return
	}
	if len(stale) == 0 {
		return
	}
	s.logger.Error("idempotency keys left locked by interrupted requests; outcome unknown",
		"severity", "P1", "alert", StaleLockAlert, "count", len(stale),
		"truncated", len(stale) == staleLockReportLimit)
	for _, l := range stale {
		s.logger.Error("idempotency key left locked by an interrupted request; check the resource's state, then record the outcome",
			"severity", "P1", "alert", StaleLockAlert,
			"tenant_id", l.TenantID, "idempotency_key", l.Key, "locked_at", l.CreatedAt)
	}
}
