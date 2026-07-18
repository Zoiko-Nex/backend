package reconciliation

import (
	"errors"
	"testing"
	"time"
)

func TestReconciliationRun_Start(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)

	t.Run("starts a valid run in RUNNING state", func(t *testing.T) {
		r := &ReconciliationRun{}
		event, err := r.Start("run_1", "tn_1", "brand_1", RunTypeUsageToRating, start, end, "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Status != StatusRunning {
			t.Errorf("expected status %s, got %s", StatusRunning, r.Status)
		}
		if r.Version != 1 {
			t.Errorf("expected version 1, got %d", r.Version)
		}
		if event.EventType != "RunStarted" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		r := &ReconciliationRun{}
		_, err := r.Start("run_1", "", "brand_1", RunTypeUsageToRating, start, end, "user_1")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing run type", func(t *testing.T) {
		r := &ReconciliationRun{}
		_, err := r.Start("run_1", "tn_1", "brand_1", "", start, end, "user_1")
		if !errors.Is(err, ErrMissingRunType) {
			t.Fatalf("expected ErrMissingRunType, got %v", err)
		}
	})

	t.Run("rejects invalid run type", func(t *testing.T) {
		r := &ReconciliationRun{}
		_, err := r.Start("run_1", "tn_1", "brand_1", "NOT_A_TYPE", start, end, "user_1")
		if !errors.Is(err, ErrInvalidRunType) {
			t.Fatalf("expected ErrInvalidRunType, got %v", err)
		}
	})

	t.Run("rejects period_start after period_end", func(t *testing.T) {
		r := &ReconciliationRun{}
		_, err := r.Start("run_1", "tn_1", "brand_1", RunTypeUsageToRating, end, start, "user_1")
		if !errors.Is(err, ErrInvalidPeriod) {
			t.Fatalf("expected ErrInvalidPeriod, got %v", err)
		}
	})

	t.Run("allows zero-value period bounds (unbounded run)", func(t *testing.T) {
		r := &ReconciliationRun{}
		_, err := r.Start("run_1", "tn_1", "brand_1", RunTypeUsageToRating, time.Time{}, time.Time{}, "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestReconciliationRun_StateTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		deleted bool
		action  func(r *ReconciliationRun) (*RunEvent, error)
		wantTo  string
		wantErr error
	}{
		{"complete from running", StatusRunning, false, func(r *ReconciliationRun) (*RunEvent, error) {
			return r.Complete(100, 95, 3, 2, 2, "notes", "u")
		}, StatusCompleted, nil},
		{"complete from completed fails (terminal)", StatusCompleted, false, func(r *ReconciliationRun) (*RunEvent, error) {
			return r.Complete(100, 95, 3, 2, 2, "notes", "u")
		}, "", ErrInvalidRunState},
		{"fail from running", StatusRunning, false, func(r *ReconciliationRun) (*RunEvent, error) {
			return r.Fail("boom", "u")
		}, StatusFailed, nil},
		{"fail from failed fails (terminal)", StatusFailed, false, func(r *ReconciliationRun) (*RunEvent, error) {
			return r.Fail("boom", "u")
		}, "", ErrInvalidRunState},
		{"partial from running", StatusRunning, false, func(r *ReconciliationRun) (*RunEvent, error) {
			return r.Partial(100, 50, 30, 20, 5, "notes", "errs", "u")
		}, StatusPartial, nil},
		{"partial from partial fails (terminal)", StatusPartial, false, func(r *ReconciliationRun) (*RunEvent, error) {
			return r.Partial(100, 50, 30, 20, 5, "notes", "errs", "u")
		}, "", ErrInvalidRunState},
		{"complete on deleted run fails", StatusRunning, true, func(r *ReconciliationRun) (*RunEvent, error) {
			return r.Complete(1, 1, 0, 0, 0, "notes", "u")
		}, "", ErrDeletedRun},
		{"fail on deleted run fails", StatusRunning, true, func(r *ReconciliationRun) (*RunEvent, error) {
			return r.Fail("boom", "u")
		}, "", ErrDeletedRun},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &ReconciliationRun{Status: tt.from, Version: 1}
			if tt.deleted {
				now := time.Now().UTC()
				r.DeletedAt = &now
			}
			event, err := tt.action(r)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.Status != tt.wantTo {
				t.Errorf("expected status %s, got %s", tt.wantTo, r.Status)
			}
			if event == nil {
				t.Fatalf("expected non-nil event")
			}
			if event.PreviousState != tt.from {
				t.Errorf("expected previous state %s, got %s", tt.from, event.PreviousState)
			}
			if r.CompletedAt == nil {
				t.Errorf("expected CompletedAt to be set on terminal transition")
			}
		})
	}
}

// TestReconciliationRun_Complete_RecordCounts hand-traces the record-count
// bookkeeping written by Complete: the domain does not itself derive
// mismatched/missing counts from a formula (that computation lives upstream,
// outside this aggregate) — Complete simply persists the caller-supplied
// tallies verbatim. This test locks that pass-through contract.
func TestReconciliationRun_Complete_RecordCounts(t *testing.T) {
	r := &ReconciliationRun{Status: StatusRunning, Version: 1}

	const checked, matched, mismatched, missing int64 = 1000, 970, 20, 10
	const leakageCases = 4

	// Sanity: the counts supplied must be internally consistent (matched +
	// mismatched + missing == checked) — this is a property of the caller,
	// not enforced by Complete itself, which is asserted below.
	if matched+mismatched+missing != checked {
		t.Fatalf("test fixture inconsistent: %d+%d+%d != %d", matched, mismatched, missing, checked)
	}

	event, err := r.Complete(checked, matched, mismatched, missing, leakageCases, "reconciled", "user_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if r.RecordsChecked != checked || r.RecordsMatched != matched || r.RecordsMismatched != mismatched || r.RecordsMissing != missing {
		t.Fatalf("record counts not persisted verbatim: got checked=%d matched=%d mismatched=%d missing=%d",
			r.RecordsChecked, r.RecordsMatched, r.RecordsMismatched, r.RecordsMissing)
	}
	if r.LeakageCasesOpened != leakageCases {
		t.Errorf("expected leakage cases opened %d, got %d", leakageCases, r.LeakageCasesOpened)
	}
	if event.RecordsChecked != checked || event.RecordsMismatched != mismatched || event.RecordsMissing != missing {
		t.Errorf("event does not mirror persisted record counts")
	}

	// Note: Complete performs no validation that matched+mismatched+missing
	// sums to checked, nor that any value is non-negative. This aggregate
	// trusts the caller (usecase layer) to have derived correct tallies from
	// the actual reconciliation comparison. There is no variance/break
	// calculation formula inside this domain package to hand-trace beyond
	// this pass-through.
}

func TestReconciliationRun_Complete_NegativeCountsNotRejected(t *testing.T) {
	// Documents current behavior: Complete does not guard against negative
	// or nonsensical counts. This is not asserted as "correct", only as the
	// present contract — flagged in the test report for the orchestrator.
	r := &ReconciliationRun{Status: StatusRunning, Version: 1}
	_, err := r.Complete(-5, -5, 0, 0, 0, "notes", "user_1")
	if err != nil {
		t.Fatalf("expected no validation error for negative counts (documenting current behavior), got %v", err)
	}
	if r.RecordsChecked != -5 {
		t.Errorf("expected negative count to be stored as-is, got %d", r.RecordsChecked)
	}
}
