package idempotency

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakePruner struct {
	gotCutoff time.Time
	called    int
	deleted   int64
	err       error
}

func (f *fakePruner) DeleteExpiredBefore(_ context.Context, cutoff time.Time) (int64, error) {
	f.called++
	f.gotCutoff = cutoff
	return f.deleted, f.err
}

func TestSweeper_SweepOnceUsesRetentionCutoff(t *testing.T) {
	p := &fakePruner{deleted: 3}
	s := NewSweeper(p, 72*time.Hour, time.Hour, nil)

	now := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	s.sweepOnce(context.Background(), now)

	if p.called != 1 {
		t.Fatalf("expected pruner called once, got %d", p.called)
	}
	want := now.Add(-72 * time.Hour)
	if !p.gotCutoff.Equal(want) {
		t.Fatalf("cutoff = %v, want %v (now - retention)", p.gotCutoff, want)
	}
}

func TestSweeper_SweepOnceSwallowsError(t *testing.T) {
	p := &fakePruner{err: errors.New("db down")}
	s := NewSweeper(p, time.Hour, time.Minute, nil)
	// Must not panic and must not propagate — a failed sweep is logged and the
	// loop keeps running so a transient DB blip doesn't kill the sweeper.
	s.sweepOnce(context.Background(), time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC))
	if p.called != 1 {
		t.Fatalf("expected pruner called once, got %d", p.called)
	}
}
