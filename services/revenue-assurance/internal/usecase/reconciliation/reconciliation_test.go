package reconciliation

import (
	"context"
	"errors"
	"testing"
	"time"

	domain "zoikonex/revenue-assurance/internal/domain/reconciliation"
)

func newUsecase() (*reconciliationUsecase, *fakeRunRepo, *fakeOutboxRepo) {
	runRepo := newFakeRunRepo()
	outboxRepo := &fakeOutboxRepo{}
	uc := &reconciliationUsecase{
		runRepo:    runRepo,
		outboxRepo: outboxRepo,
		txManager:  &fakeTxManager{},
	}
	return uc, runRepo, outboxRepo
}

var periodStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
var periodEnd = time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)

func TestStartRun(t *testing.T) {
	t.Run("starts a run, persists it, and writes exactly one outbox event", func(t *testing.T) {
		uc, runRepo, outboxRepo := newUsecase()

		run, err := uc.StartRun(context.Background(), "tn_1", "brand_1", domain.RunTypeUsageToRating, periodStart, periodEnd, "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if run.Status != domain.StatusRunning {
			t.Errorf("expected status %s, got %s", domain.StatusRunning, run.Status)
		}
		if len(runRepo.runs) != 1 {
			t.Errorf("expected 1 persisted run, got %d", len(runRepo.runs))
		}
		if len(outboxRepo.messages) != 1 {
			t.Fatalf("expected 1 outbox message, got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[0].EventType != "assurance.reconciliation_run.started.v1" {
			t.Errorf("unexpected event type %s", outboxRepo.messages[0].EventType)
		}
	})

	t.Run("propagates domain validation error without persisting or writing outbox", func(t *testing.T) {
		uc, runRepo, outboxRepo := newUsecase()
		_, err := uc.StartRun(context.Background(), "", "brand_1", domain.RunTypeUsageToRating, periodStart, periodEnd, "user_1")
		if !errors.Is(err, domain.ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
		if len(runRepo.runs) != 0 || len(outboxRepo.messages) != 0 {
			t.Errorf("expected no side effects on validation failure")
		}
	})

	t.Run("propagates invalid period error", func(t *testing.T) {
		uc, _, _ := newUsecase()
		_, err := uc.StartRun(context.Background(), "tn_1", "brand_1", domain.RunTypeUsageToRating, periodEnd, periodStart, "user_1")
		if !errors.Is(err, domain.ErrInvalidPeriod) {
			t.Fatalf("expected ErrInvalidPeriod, got %v", err)
		}
	})

	t.Run("propagates repository create failure and writes no outbox", func(t *testing.T) {
		uc, runRepo, outboxRepo := newUsecase()
		runRepo.createErr = errors.New("db down")
		_, err := uc.StartRun(context.Background(), "tn_1", "brand_1", domain.RunTypeUsageToRating, periodStart, periodEnd, "user_1")
		if err == nil || err.Error() != "db down" {
			t.Fatalf("expected repository error to propagate, got %v", err)
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when create fails, got %d", len(outboxRepo.messages))
		}
	})
}

func TestCompleteRun(t *testing.T) {
	t.Run("completes a running run with the supplied tallies", func(t *testing.T) {
		uc, runRepo, outboxRepo := newUsecase()
		run, _ := uc.StartRun(context.Background(), "tn_1", "brand_1", domain.RunTypeUsageToRating, periodStart, periodEnd, "user_1")

		err := uc.CompleteRun(context.Background(), "tn_1", run.ID, 1000, 970, 20, 10, 4, "reconciled", "ev_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", run.ID)
		if stored.Status != domain.StatusCompleted {
			t.Errorf("expected status %s, got %s", domain.StatusCompleted, stored.Status)
		}
		if stored.RecordsChecked != 1000 || stored.RecordsMismatched != 20 || stored.RecordsMissing != 10 {
			t.Errorf("record counts not persisted correctly: %+v", stored)
		}
		if stored.LeakageCasesOpened != 4 {
			t.Errorf("expected 4 leakage cases opened, got %d", stored.LeakageCasesOpened)
		}
		if len(outboxRepo.messages) != 2 { // started + completed
			t.Errorf("expected 2 outbox messages total, got %d", len(outboxRepo.messages))
		}
	})

	t.Run("returns ErrRunNotFound for unknown run and writes no additional outbox", func(t *testing.T) {
		uc, _, outboxRepo := newUsecase()
		err := uc.CompleteRun(context.Background(), "tn_1", "missing", 1, 1, 0, 0, 0, "notes", "ev_1", "user_1")
		if !errors.Is(err, domain.ErrRunNotFound) {
			t.Fatalf("expected ErrRunNotFound, got %v", err)
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message, got %d", len(outboxRepo.messages))
		}
	})

	t.Run("returns ErrInvalidRunState on illegal transition (already completed)", func(t *testing.T) {
		uc, runRepo, outboxRepo := newUsecase()
		run, _ := uc.StartRun(context.Background(), "tn_1", "brand_1", domain.RunTypeUsageToRating, periodStart, periodEnd, "user_1")
		_ = uc.CompleteRun(context.Background(), "tn_1", run.ID, 100, 100, 0, 0, 0, "notes", "ev_1", "user_1")
		outboxRepo.messages = nil

		err := uc.CompleteRun(context.Background(), "tn_1", run.ID, 100, 100, 0, 0, 0, "notes again", "ev_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidRunState) {
			t.Fatalf("expected ErrInvalidRunState, got %v", err)
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on illegal transition, got %d", len(outboxRepo.messages))
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", run.ID)
		if stored.RecordsChecked != 100 {
			t.Errorf("expected original tallies to remain unchanged, got %d", stored.RecordsChecked)
		}
	})

	t.Run("propagates repository update failure", func(t *testing.T) {
		uc, runRepo, outboxRepo := newUsecase()
		run, _ := uc.StartRun(context.Background(), "tn_1", "brand_1", domain.RunTypeUsageToRating, periodStart, periodEnd, "user_1")
		runRepo.updateErr = errors.New("db down")

		err := uc.CompleteRun(context.Background(), "tn_1", run.ID, 1, 1, 0, 0, 0, "notes", "ev_1", "user_1")
		if err == nil || err.Error() != "db down" {
			t.Fatalf("expected repository error to propagate, got %v", err)
		}
		if len(outboxRepo.messages) != 1 { // only the StartRun event
			t.Errorf("expected no additional outbox message when update fails, got %d", len(outboxRepo.messages))
		}
	})
}

func TestFailRun(t *testing.T) {
	t.Run("fails a running run", func(t *testing.T) {
		uc, runRepo, _ := newUsecase()
		run, _ := uc.StartRun(context.Background(), "tn_1", "brand_1", domain.RunTypeUsageToRating, periodStart, periodEnd, "user_1")

		if err := uc.FailRun(context.Background(), "tn_1", run.ID, "connection timeout", "user_1"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", run.ID)
		if stored.Status != domain.StatusFailed {
			t.Errorf("expected status %s, got %s", domain.StatusFailed, stored.Status)
		}
		if stored.ErrorDetails != "connection timeout" {
			t.Errorf("expected error details to be set")
		}
	})

	t.Run("returns ErrRunNotFound for unknown run", func(t *testing.T) {
		uc, _, _ := newUsecase()
		err := uc.FailRun(context.Background(), "tn_1", "missing", "boom", "user_1")
		if !errors.Is(err, domain.ErrRunNotFound) {
			t.Fatalf("expected ErrRunNotFound, got %v", err)
		}
	})

	t.Run("returns ErrInvalidRunState on illegal transition from terminal state", func(t *testing.T) {
		uc, _, _ := newUsecase()
		run, _ := uc.StartRun(context.Background(), "tn_1", "brand_1", domain.RunTypeUsageToRating, periodStart, periodEnd, "user_1")
		_ = uc.FailRun(context.Background(), "tn_1", run.ID, "boom", "user_1")

		err := uc.FailRun(context.Background(), "tn_1", run.ID, "boom again", "user_1")
		if !errors.Is(err, domain.ErrInvalidRunState) {
			t.Fatalf("expected ErrInvalidRunState, got %v", err)
		}
	})
}

func TestPartialRun(t *testing.T) {
	t.Run("marks a running run as partial with tallies and error details", func(t *testing.T) {
		uc, runRepo, _ := newUsecase()
		run, _ := uc.StartRun(context.Background(), "tn_1", "brand_1", domain.RunTypeUsageToRating, periodStart, periodEnd, "user_1")

		err := uc.PartialRun(context.Background(), "tn_1", run.ID, 500, 300, 150, 50, 8, "notes", "segment 2 failed", "ev_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", run.ID)
		if stored.Status != domain.StatusPartial {
			t.Errorf("expected status %s, got %s", domain.StatusPartial, stored.Status)
		}
		if stored.RecordsMismatched != 150 || stored.RecordsMissing != 50 {
			t.Errorf("record counts not persisted correctly: %+v", stored)
		}
		if stored.ErrorDetails != "segment 2 failed" {
			t.Errorf("expected error details to be set")
		}
	})

	t.Run("returns ErrRunNotFound for unknown run", func(t *testing.T) {
		uc, _, _ := newUsecase()
		err := uc.PartialRun(context.Background(), "tn_1", "missing", 1, 1, 0, 0, 0, "notes", "errs", "ev_1", "user_1")
		if !errors.Is(err, domain.ErrRunNotFound) {
			t.Fatalf("expected ErrRunNotFound, got %v", err)
		}
	})
}

func TestGetRun(t *testing.T) {
	t.Run("returns the run", func(t *testing.T) {
		uc, _, _ := newUsecase()
		run, _ := uc.StartRun(context.Background(), "tn_1", "brand_1", domain.RunTypeUsageToRating, periodStart, periodEnd, "user_1")

		got, err := uc.GetRun(context.Background(), "tn_1", run.ID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != run.ID {
			t.Errorf("expected run %s, got %s", run.ID, got.ID)
		}
	})

	t.Run("returns ErrRunNotFound when repository returns nil", func(t *testing.T) {
		uc, _, _ := newUsecase()
		_, err := uc.GetRun(context.Background(), "tn_1", "missing")
		if !errors.Is(err, domain.ErrRunNotFound) {
			t.Fatalf("expected ErrRunNotFound, got %v", err)
		}
	})

	t.Run("propagates repository error", func(t *testing.T) {
		uc, runRepo, _ := newUsecase()
		runRepo.getErr = errors.New("db down")
		_, err := uc.GetRun(context.Background(), "tn_1", "any")
		if err == nil || err.Error() != "db down" {
			t.Fatalf("expected repository error to propagate, got %v", err)
		}
	})
}

func TestGetDashboard(t *testing.T) {
	t.Run("returns status counts from repository", func(t *testing.T) {
		uc, runRepo, _ := newUsecase()
		runRepo.statusCounts = map[string]int{domain.StatusRunning: 1, domain.StatusCompleted: 5}

		dash, err := uc.GetDashboard(context.Background(), "tn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dash[domain.StatusCompleted] != 5 {
			t.Errorf("expected 5 completed runs, got %d", dash[domain.StatusCompleted])
		}
	})

	t.Run("propagates repository error", func(t *testing.T) {
		uc, runRepo, _ := newUsecase()
		runRepo.countErr = errors.New("db down")
		_, err := uc.GetDashboard(context.Background(), "tn_1")
		if err == nil || err.Error() != "db down" {
			t.Fatalf("expected repository error to propagate, got %v", err)
		}
	})
}
