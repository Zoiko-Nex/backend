package scheduler

import (
	"context"
	"testing"
	"time"
)

func TestNewReconciliationRunner_RegisterAndIsDue(t *testing.T) {
	r := NewReconciliationRunner(1 * time.Minute)

	// No last run → always due
	p := ProfileDef{
		ProfileID:     "prof-001",
		TenantID:      "tenant-abc",
		DomainName:    "Payments",
		PartnerName:   "StripeGateway",
		IntervalHours: 1,
	}
	r.RegisterProfile(p)

	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.isDue(&r.profiles[0], time.Now()) {
		t.Error("expected profile with no last run to be due immediately")
	}
}

func TestIsDue_NotYetDue(t *testing.T) {
	r := NewReconciliationRunner(1 * time.Minute)
	last := time.Now().Add(-30 * time.Minute) // ran 30 min ago, interval is 1h
	p := ProfileDef{
		ProfileID:     "prof-002",
		IntervalHours: 1,
		LastRunAt:     &last,
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isDue(&p, time.Now()) {
		t.Error("expected profile to NOT be due after 30 min with 1h interval")
	}
}

func TestIsDue_OverdueProfile(t *testing.T) {
	r := NewReconciliationRunner(1 * time.Minute)
	last := time.Now().Add(-90 * time.Minute) // 90 min ago, interval is 1h → overdue
	p := ProfileDef{
		ProfileID:     "prof-003",
		IntervalHours: 1,
		LastRunAt:     &last,
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.isDue(&p, time.Now()) {
		t.Error("expected profile to be due after 90 min with 1h interval")
	}
}

func TestIdempotencyGuard_NoDoubleRun(t *testing.T) {
	r := NewReconciliationRunner(1 * time.Millisecond)
	p := ProfileDef{
		ProfileID:     "prof-idempotent",
		TenantID:      "tenant-xyz",
		DomainName:    "Test",
		PartnerName:   "TestPartner",
		IntervalHours: 1,
	}
	r.RegisterProfile(p)

	// Manually mark as in-progress
	r.mu.Lock()
	r.activeRuns["prof-idempotent"] = true
	r.mu.Unlock()

	// tick should skip the in-progress profile
	r.tick(time.Now())

	// The run list should be empty since we blocked execution
	runs := r.ListRuns()
	if len(runs) != 0 {
		t.Errorf("expected 0 runs due to idempotency guard, got %d", len(runs))
	}
}

func TestRunnerStops_OnContextCancel(t *testing.T) {
	r := NewReconciliationRunner(100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	done := make(chan struct{})
	go func() {
		r.Start(ctx)
		close(done)
	}()

	select {
	case <-done:
		// OK — runner stopped when context was cancelled
	case <-time.After(1 * time.Second):
		t.Error("runner did not stop within 1s of context cancellation")
	}
}
