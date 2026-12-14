package leakage

import (
	"context"
	"errors"
	"testing"

	domain "zoikonex/revenue-assurance/internal/domain/leakage"
)

func amt(v int64) *int64 { return &v }

func newUsecase() (*leakageCaseUsecase, *fakeCaseRepo, *fakeOutboxRepo) {
	caseRepo := newFakeCaseRepo()
	outboxRepo := &fakeOutboxRepo{}
	uc := &leakageCaseUsecase{
		caseRepo:   caseRepo,
		outboxRepo: outboxRepo,
		txManager:  &fakeTxManager{},
	}
	return uc, caseRepo, outboxRepo
}

func TestOpenCase(t *testing.T) {
	t.Run("opens a case, persists it, and writes exactly one outbox event", func(t *testing.T) {
		uc, caseRepo, outboxRepo := newUsecase()

		lc, err := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, "", "usage w/o rating", amt(2000000), "USD", "usage", "usg_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if lc.Status != domain.StatusOpen {
			t.Errorf("expected status %s, got %s", domain.StatusOpen, lc.Status)
		}
		// severity blank -> auto-derived: 2,000,000 minor units >= HIGH threshold (1,000,000)
		if lc.Severity != domain.SeverityHigh {
			t.Errorf("expected auto-derived severity HIGH, got %s", lc.Severity)
		}
		if len(caseRepo.cases) != 1 {
			t.Errorf("expected 1 persisted case, got %d", len(caseRepo.cases))
		}
		if len(outboxRepo.messages) != 1 {
			t.Fatalf("expected 1 outbox message, got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[0].EventType != "assurance.leakage_case.opened.v1" {
			t.Errorf("unexpected event type %s", outboxRepo.messages[0].EventType)
		}
		if outboxRepo.messages[0].AggregateType != "leakage_case" {
			t.Errorf("unexpected aggregate type %s", outboxRepo.messages[0].AggregateType)
		}
	})

	t.Run("respects explicitly supplied severity over auto-derivation", func(t *testing.T) {
		uc, caseRepo, _ := newUsecase()
		lc, err := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityLow, "desc", amt(999999999), "USD", "", "", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if lc.Severity != domain.SeverityLow {
			t.Errorf("expected explicit severity LOW to be preserved, got %s", lc.Severity)
		}
		_ = caseRepo
	})

	t.Run("propagates domain validation error without persisting or writing outbox", func(t *testing.T) {
		uc, caseRepo, outboxRepo := newUsecase()
		_, err := uc.OpenCase(context.Background(), "", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityHigh, "desc", nil, "", "", "", "user_1")
		if !errors.Is(err, domain.ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
		if len(caseRepo.cases) != 0 {
			t.Errorf("expected no persisted case on validation failure, got %d", len(caseRepo.cases))
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure, got %d", len(outboxRepo.messages))
		}
	})

	t.Run("propagates repository create failure and rolls back (no outbox)", func(t *testing.T) {
		uc, caseRepo, outboxRepo := newUsecase()
		caseRepo.createErr = errors.New("db down")
		_, err := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityHigh, "desc", nil, "", "", "", "user_1")
		if err == nil || err.Error() != "db down" {
			t.Fatalf("expected repository error to propagate, got %v", err)
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when create fails, got %d", len(outboxRepo.messages))
		}
	})
}

func TestInvestigateCase(t *testing.T) {
	t.Run("transitions an open case to under investigation", func(t *testing.T) {
		uc, caseRepo, outboxRepo := newUsecase()
		lc, _ := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityHigh, "desc", nil, "", "", "", "user_1")

		err := uc.InvestigateCase(context.Background(), "tn_1", lc.ID, "analyst_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := caseRepo.GetByID(context.Background(), "tn_1", lc.ID)
		if stored.Status != domain.StatusUnderInvestigation {
			t.Errorf("expected status %s, got %s", domain.StatusUnderInvestigation, stored.Status)
		}
		if stored.AssignedTo != "analyst_1" {
			t.Errorf("expected assigned_to to be set")
		}
		if len(outboxRepo.messages) != 2 { // open + investigate
			t.Errorf("expected 2 outbox messages total, got %d", len(outboxRepo.messages))
		}
	})

	t.Run("returns ErrCaseNotFound for unknown case and writes no outbox", func(t *testing.T) {
		uc, _, outboxRepo := newUsecase()
		err := uc.InvestigateCase(context.Background(), "tn_1", "missing_case", "analyst_1", "user_1")
		if !errors.Is(err, domain.ErrCaseNotFound) {
			t.Fatalf("expected ErrCaseNotFound, got %v", err)
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message, got %d", len(outboxRepo.messages))
		}
	})

	t.Run("returns ErrInvalidCaseState on illegal transition (already resolved)", func(t *testing.T) {
		uc, caseRepo, outboxRepo := newUsecase()
		lc, _ := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityHigh, "desc", nil, "", "", "", "user_1")
		if err := uc.ResolveCase(context.Background(), "tn_1", lc.ID, "fixed", "user_1"); err != nil {
			t.Fatalf("setup: unexpected error resolving: %v", err)
		}
		outboxRepo.messages = nil // reset counter for the assertion below

		err := uc.InvestigateCase(context.Background(), "tn_1", lc.ID, "analyst_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidCaseState) {
			t.Fatalf("expected ErrInvalidCaseState, got %v", err)
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on illegal transition, got %d", len(outboxRepo.messages))
		}
		stored, _ := caseRepo.GetByID(context.Background(), "tn_1", lc.ID)
		if stored.Status != domain.StatusResolved {
			t.Errorf("expected case to remain RESOLVED, got %s", stored.Status)
		}
	})

	t.Run("propagates repository GetByID failure", func(t *testing.T) {
		uc, caseRepo, _ := newUsecase()
		caseRepo.getErr = errors.New("db down")
		err := uc.InvestigateCase(context.Background(), "tn_1", "any", "analyst_1", "user_1")
		if err == nil || err.Error() != "db down" {
			t.Fatalf("expected repository error to propagate, got %v", err)
		}
	})
}

func TestResolveCase(t *testing.T) {
	t.Run("resolves an open case", func(t *testing.T) {
		uc, caseRepo, _ := newUsecase()
		lc, _ := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityHigh, "desc", nil, "", "", "", "user_1")

		if err := uc.ResolveCase(context.Background(), "tn_1", lc.ID, "corrected", "user_1"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := caseRepo.GetByID(context.Background(), "tn_1", lc.ID)
		if stored.Status != domain.StatusResolved {
			t.Errorf("expected status %s, got %s", domain.StatusResolved, stored.Status)
		}
		if stored.ResolutionNotes != "corrected" {
			t.Errorf("expected resolution notes to be set")
		}
	})

	t.Run("returns ErrCaseNotFound for unknown case", func(t *testing.T) {
		uc, _, _ := newUsecase()
		err := uc.ResolveCase(context.Background(), "tn_1", "missing", "notes", "user_1")
		if !errors.Is(err, domain.ErrCaseNotFound) {
			t.Fatalf("expected ErrCaseNotFound, got %v", err)
		}
	})

	t.Run("propagates repository update failure", func(t *testing.T) {
		uc, caseRepo, outboxRepo := newUsecase()
		lc, _ := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityHigh, "desc", nil, "", "", "", "user_1")
		caseRepo.updateErr = errors.New("db down")

		err := uc.ResolveCase(context.Background(), "tn_1", lc.ID, "notes", "user_1")
		if err == nil || err.Error() != "db down" {
			t.Fatalf("expected repository error to propagate, got %v", err)
		}
		if len(outboxRepo.messages) != 1 { // only the original OpenCase event
			t.Errorf("expected no additional outbox message when update fails, got %d", len(outboxRepo.messages))
		}
	})
}

func TestWriteOffCase(t *testing.T) {
	t.Run("writes off an open case", func(t *testing.T) {
		uc, caseRepo, _ := newUsecase()
		lc, _ := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityHigh, "desc", amt(500), "USD", "", "", "user_1")

		if err := uc.WriteOffCase(context.Background(), "tn_1", lc.ID, "business accepted", "user_1"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := caseRepo.GetByID(context.Background(), "tn_1", lc.ID)
		if stored.Status != domain.StatusWrittenOff {
			t.Errorf("expected status %s, got %s", domain.StatusWrittenOff, stored.Status)
		}
	})

	t.Run("returns ErrCaseNotFound for unknown case", func(t *testing.T) {
		uc, _, _ := newUsecase()
		err := uc.WriteOffCase(context.Background(), "tn_1", "missing", "reason", "user_1")
		if !errors.Is(err, domain.ErrCaseNotFound) {
			t.Fatalf("expected ErrCaseNotFound, got %v", err)
		}
	})

	t.Run("returns ErrInvalidCaseState on illegal transition from terminal state", func(t *testing.T) {
		uc, _, _ := newUsecase()
		lc, _ := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityHigh, "desc", nil, "", "", "", "user_1")
		_ = uc.WriteOffCase(context.Background(), "tn_1", lc.ID, "reason", "user_1")

		err := uc.WriteOffCase(context.Background(), "tn_1", lc.ID, "reason again", "user_1")
		if !errors.Is(err, domain.ErrInvalidCaseState) {
			t.Fatalf("expected ErrInvalidCaseState, got %v", err)
		}
	})
}

func TestMarkFalsePositive(t *testing.T) {
	t.Run("marks an open case as false positive", func(t *testing.T) {
		uc, caseRepo, _ := newUsecase()
		lc, _ := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityHigh, "desc", nil, "", "", "", "user_1")

		if err := uc.MarkFalsePositive(context.Background(), "tn_1", lc.ID, "timing artefact", "user_1"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := caseRepo.GetByID(context.Background(), "tn_1", lc.ID)
		if stored.Status != domain.StatusFalsePositive {
			t.Errorf("expected status %s, got %s", domain.StatusFalsePositive, stored.Status)
		}
	})

	t.Run("returns ErrCaseNotFound for unknown case", func(t *testing.T) {
		uc, _, _ := newUsecase()
		err := uc.MarkFalsePositive(context.Background(), "tn_1", "missing", "reason", "user_1")
		if !errors.Is(err, domain.ErrCaseNotFound) {
			t.Fatalf("expected ErrCaseNotFound, got %v", err)
		}
	})
}

func TestGetCase(t *testing.T) {
	t.Run("returns the case", func(t *testing.T) {
		uc, _, _ := newUsecase()
		lc, _ := uc.OpenCase(context.Background(), "tn_1", "brand_1", "run_1", domain.LeakageTypeUnratedUsage, domain.SeverityHigh, "desc", nil, "", "", "", "user_1")

		got, err := uc.GetCase(context.Background(), "tn_1", lc.ID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != lc.ID {
			t.Errorf("expected case %s, got %s", lc.ID, got.ID)
		}
	})

	t.Run("returns ErrCaseNotFound when repository returns nil", func(t *testing.T) {
		uc, _, _ := newUsecase()
		_, err := uc.GetCase(context.Background(), "tn_1", "missing")
		if !errors.Is(err, domain.ErrCaseNotFound) {
			t.Fatalf("expected ErrCaseNotFound, got %v", err)
		}
	})

	t.Run("propagates repository error", func(t *testing.T) {
		uc, caseRepo, _ := newUsecase()
		caseRepo.getErr = errors.New("db down")
		_, err := uc.GetCase(context.Background(), "tn_1", "any")
		if err == nil || err.Error() != "db down" {
			t.Fatalf("expected repository error to propagate, got %v", err)
		}
	})
}

func TestGetDashboard(t *testing.T) {
	t.Run("aggregates severity and status counts", func(t *testing.T) {
		uc, caseRepo, _ := newUsecase()
		caseRepo.severityCounts = map[string]int{domain.SeverityHigh: 3, domain.SeverityLow: 1}
		caseRepo.statusCounts = map[string]int{domain.StatusOpen: 2, domain.StatusResolved: 2}

		dash, err := uc.GetDashboard(context.Background(), "tn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		sev := dash["severity_counts"].(map[string]int)
		if sev[domain.SeverityHigh] != 3 {
			t.Errorf("expected 3 high-severity cases, got %d", sev[domain.SeverityHigh])
		}
		status := dash["status_counts"].(map[string]int)
		if status[domain.StatusOpen] != 2 {
			t.Errorf("expected 2 open cases, got %d", status[domain.StatusOpen])
		}
	})

	t.Run("propagates severity count failure before calling status count", func(t *testing.T) {
		uc, caseRepo, _ := newUsecase()
		caseRepo.countErr = errors.New("db down")
		_, err := uc.GetDashboard(context.Background(), "tn_1")
		if err == nil || err.Error() != "db down" {
			t.Fatalf("expected repository error to propagate, got %v", err)
		}
	})
}

func TestListByRunIsTenantScoped(t *testing.T) {
	uc, caseRepo, _ := newUsecase()
	caseRepo.cases["c_1"] = &domain.LeakageCase{ID: "c_1", TenantID: "tn_1", RunID: "run_1"}
	caseRepo.cases["c_2"] = &domain.LeakageCase{ID: "c_2", TenantID: "tn_1", RunID: "run_2"}
	// Same run ID, another tenant: must never be returned to tn_1.
	caseRepo.cases["c_3"] = &domain.LeakageCase{ID: "c_3", TenantID: "tn_2", RunID: "run_1"}

	got, err := uc.ListByRun(context.Background(), "tn_1", "run_1", 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 || got[0].ID != "c_1" {
		t.Fatalf("expected only tn_1's case c_1, got %+v", got)
	}
}
