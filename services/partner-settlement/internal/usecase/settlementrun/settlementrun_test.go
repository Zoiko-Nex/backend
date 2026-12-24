package settlementrun

import (
	"context"
	"errors"
	"testing"
	"time"
	costlinedomain "zoikonex/partner-settlement/internal/domain/costline"

	domain "zoikonex/partner-settlement/internal/domain/settlementrun"
)

func newUsecase(runRepo *fakeRunRepo, outboxRepo *fakeOutboxRepo) SettlementRunUsecase {
	return NewSettlementRunUsecase(runRepo, outboxRepo, newFakeCostLineRepo(), &fakeTxManager{})
}

func periodBounds() (time.Time, time.Time) {
	return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
}

func TestSettlementRunUsecase_CreateRun(t *testing.T) {
	t.Run("creates a run and writes event + evidence outbox entries", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)
		start, end := periodBounds()

		run, err := uc.CreateRun(context.Background(), "tn_1", "brand_1", "partner_1", "Partner One", "USD", "USD", "pv_1", start, end, "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if run.Status != domain.StatusOpen {
			t.Errorf("expected status %s, got %s", domain.StatusOpen, run.Status)
		}

		stored, _ := runRepo.GetByID(context.Background(), "tn_1", run.ID)
		if stored == nil {
			t.Fatalf("expected run to be persisted")
		}
		if len(outboxRepo.messages) != 2 {
			t.Fatalf("expected 2 outbox messages (event + evidence), got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[0].EventType != "settlement.run.created.v1" {
			t.Errorf("unexpected event type %s", outboxRepo.messages[0].EventType)
		}
		if outboxRepo.messages[1].EventType != "evidence.settlement.period_opened.v1" {
			t.Errorf("unexpected evidence event type %s", outboxRepo.messages[1].EventType)
		}
	})

	t.Run("invalid period is rejected before persistence", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)
		start, end := periodBounds()

		_, err := uc.CreateRun(context.Background(), "tn_1", "brand_1", "partner_1", "Partner One", "USD", "USD", "pv_1", end, start, "user_1")
		if !errors.Is(err, domain.ErrInvalidPeriod) {
			t.Fatalf("expected ErrInvalidPeriod, got %v", err)
		}
		if runRepo.createCalls != 0 {
			t.Errorf("expected no create call on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox messages on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox writes", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.createErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)
		start, end := periodBounds()

		_, err := uc.CreateRun(context.Background(), "tn_1", "brand_1", "partner_1", "Partner One", "USD", "USD", "pv_1", start, end, "user_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox messages when persistence fails")
		}
	})
}

func TestSettlementRunUsecase_CloseRun(t *testing.T) {
	t.Run("closes an open run and stores financial totals", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusOpen, Version: 1, CurrencyCode: "USD"}
		outboxRepo := &fakeOutboxRepo{}
		lines := newFakeCostLineRepo()
		lines.runSummary = costlinedomain.RunSummary{CostMinorUnits: 200000, RevenueMinorUnits: 150000, Lines: 12}
		uc := NewSettlementRunUsecase(runRepo, outboxRepo, lines, &fakeTxManager{})

		// The totals come from the run's cost lines, not from the caller.
		err := uc.CloseRun(context.Background(), "tn_1", "run_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", "run_1")
		if stored.Status != domain.StatusClosed {
			t.Errorf("expected status %s, got %s", domain.StatusClosed, stored.Status)
		}
		if stored.TotalCostMinorUnits != 200000 || stored.TotalRevenueMinorUnits != 150000 || stored.CostLineCount != 12 {
			t.Errorf("totals not taken from cost lines: %+v", stored)
		}
		if stored.NetSettlementMinorUnits != nil {
			t.Errorf("net settlement must stay unset without approved terms, got %d", *stored.NetSettlementMinorUnits)
		}
		if len(outboxRepo.messages) != 2 {
			t.Fatalf("expected 2 outbox messages (event + evidence), got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[0].EventType != "settlement.period.closed.v1" {
			t.Errorf("unexpected event type %s", outboxRepo.messages[0].EventType)
		}
		if outboxRepo.messages[1].EventType != "evidence.settlement.period_closed.v1" {
			t.Errorf("unexpected evidence event type %s", outboxRepo.messages[1].EventType)
		}
	})

	t.Run("errors when run does not exist", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.CloseRun(context.Background(), "tn_1", "does_not_exist", "user_1")
		if !errors.Is(err, domain.ErrRunNotFound) {
			t.Fatalf("expected ErrRunNotFound, got %v", err)
		}
	})

	t.Run("illegal state transition is rejected and not persisted", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusSettled, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.CloseRun(context.Background(), "tn_1", "run_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidRunState) {
			t.Fatalf("expected ErrInvalidRunState, got %v", err)
		}
		if runRepo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestSettlementRunUsecase_GenerateStatement(t *testing.T) {
	t.Run("generates a statement for a closed run", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusClosed, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.GenerateStatement(context.Background(), "tn_1", "run_1", "stmt_ref_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", "run_1")
		if stored.Status != domain.StatusStatementGenerated {
			t.Errorf("expected status %s, got %s", domain.StatusStatementGenerated, stored.Status)
		}
		if stored.StatementRef != "stmt_ref_1" {
			t.Errorf("expected StatementRef stmt_ref_1, got %s", stored.StatementRef)
		}
	})

	t.Run("cannot generate a statement for an open run", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusOpen, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.GenerateStatement(context.Background(), "tn_1", "run_1", "stmt_ref_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidRunState) {
			t.Fatalf("expected ErrInvalidRunState, got %v", err)
		}
		if runRepo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestSettlementRunUsecase_ApproveRun(t *testing.T) {
	t.Run("approves a statement-generated run when approvedBy is a human actor", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusStatementGenerated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.ApproveRun(context.Background(), "tn_1", "run_1", "human_approver_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", "run_1")
		if stored.Status != domain.StatusApproved {
			t.Errorf("expected status %s, got %s", domain.StatusApproved, stored.Status)
		}
		if stored.ApprovedBy != "human_approver_1" {
			t.Errorf("expected ApprovedBy human_approver_1, got %s", stored.ApprovedBy)
		}
	})

	t.Run("rejects AI approval (empty approvedBy) per ADR-008, and nothing is persisted", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusStatementGenerated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.ApproveRun(context.Background(), "tn_1", "run_1", "", "ai_agent_1")
		if !errors.Is(err, domain.ErrAIApprovalDenied) {
			t.Fatalf("expected ErrAIApprovalDenied, got %v", err)
		}
		if runRepo.updateCalls != 0 {
			t.Errorf("expected no update call when approval is denied")
		}
		if runRepo.getErr != nil {
			t.Fatalf("unexpected getErr set")
		}
		// The AI-approval guard runs before the run is even fetched.
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", "run_1")
		if stored.Status != domain.StatusStatementGenerated {
			t.Errorf("expected run status to remain unchanged, got %s", stored.Status)
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox messages when approval is denied")
		}
	})
}

func TestSettlementRunUsecase_InitiatePayment(t *testing.T) {
	approvedNet := int64(5000)
	t.Run("initiates payment for an approved run", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusApproved, Version: 1, NetSettlementMinorUnits: &approvedNet, SettlementCurrency: "USD"}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.InitiatePayment(context.Background(), "tn_1", "run_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", "run_1")
		if stored.Status != domain.StatusPaymentInitiated {
			t.Errorf("expected status %s, got %s", domain.StatusPaymentInitiated, stored.Status)
		}
	})

	t.Run("cannot initiate payment for an open run", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusOpen, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.InitiatePayment(context.Background(), "tn_1", "run_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidRunState) {
			t.Fatalf("expected ErrInvalidRunState, got %v", err)
		}
	})
}

func TestSettlementRunUsecase_SettleRun(t *testing.T) {
	t.Run("settles a payment-initiated run", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusPaymentInitiated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.SettleRun(context.Background(), "tn_1", "run_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", "run_1")
		if stored.Status != domain.StatusSettled {
			t.Errorf("expected status %s, got %s", domain.StatusSettled, stored.Status)
		}
	})

	t.Run("cannot settle an approved (not yet payment-initiated) run", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusApproved, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.SettleRun(context.Background(), "tn_1", "run_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidRunState) {
			t.Fatalf("expected ErrInvalidRunState, got %v", err)
		}
	})
}

func TestSettlementRunUsecase_DisputeRun(t *testing.T) {
	t.Run("disputes a closed run and writes only the run event (no evidence event configured)", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusClosed, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.DisputeRun(context.Background(), "tn_1", "run_1", "amount mismatch", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", "run_1")
		if stored.Status != domain.StatusDisputed {
			t.Errorf("expected status %s, got %s", domain.StatusDisputed, stored.Status)
		}
		if stored.DisputeReason != "amount mismatch" {
			t.Errorf("expected DisputeReason to be recorded, got %s", stored.DisputeReason)
		}
		if len(outboxRepo.messages) != 1 {
			t.Fatalf("expected exactly 1 outbox message (DisputeRun has no evidence event), got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[0].EventType != "settlement.run.disputed.v1" {
			t.Errorf("unexpected event type %s", outboxRepo.messages[0].EventType)
		}
	})

	t.Run("cannot dispute an open run", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusOpen, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.DisputeRun(context.Background(), "tn_1", "run_1", "reason", "user_1")
		if !errors.Is(err, domain.ErrInvalidRunState) {
			t.Fatalf("expected ErrInvalidRunState, got %v", err)
		}
	})
}

func TestSettlementRunUsecase_MarkAdjustmentPending(t *testing.T) {
	t.Run("marks a settled run for post-settlement adjustment", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusSettled, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.MarkAdjustmentPending(context.Background(), "tn_1", "run_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := runRepo.GetByID(context.Background(), "tn_1", "run_1")
		if stored.Status != domain.StatusAdjustmentPending {
			t.Errorf("expected status %s, got %s", domain.StatusAdjustmentPending, stored.Status)
		}
	})

	t.Run("cannot mark adjustment pending on an open run", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusOpen, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := newUsecase(runRepo, outboxRepo)

		err := uc.MarkAdjustmentPending(context.Background(), "tn_1", "run_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidRunState) {
			t.Fatalf("expected ErrInvalidRunState, got %v", err)
		}
	})
}

func TestSettlementRunUsecase_GetRun(t *testing.T) {
	t.Run("returns persisted run", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusOpen}
		uc := newUsecase(runRepo, &fakeOutboxRepo{})

		got, err := uc.GetRun(context.Background(), "tn_1", "run_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != "run_1" {
			t.Errorf("expected run_1, got %s", got.ID)
		}
	})

	t.Run("errors when run does not exist", func(t *testing.T) {
		runRepo := newFakeRunRepo()
		uc := newUsecase(runRepo, &fakeOutboxRepo{})

		_, err := uc.GetRun(context.Background(), "tn_1", "does_not_exist")
		if !errors.Is(err, domain.ErrRunNotFound) {
			t.Fatalf("expected ErrRunNotFound, got %v", err)
		}
	})
}

func TestSettlementRunUsecase_ListRuns(t *testing.T) {
	runRepo := newFakeRunRepo()
	runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1"}
	runRepo.runs["run_2"] = &domain.SettlementRun{ID: "run_2", TenantID: "tn_2"}
	uc := newUsecase(runRepo, &fakeOutboxRepo{})

	got, _, err := uc.ListRuns(context.Background(), "tn_1", "", "", 10, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 run, got %d", len(got))
	}

	runRepo.listErr = errors.New("db unavailable")
	_, _, err = uc.ListRuns(context.Background(), "tn_1", "", "", 10, "")
	if err == nil {
		t.Fatalf("expected error from repository failure")
	}
}

func TestSettlementRunUsecase_GetDashboard(t *testing.T) {
	runRepo := newFakeRunRepo()
	runRepo.runs["run_1"] = &domain.SettlementRun{ID: "run_1", TenantID: "tn_1", Status: domain.StatusOpen}
	runRepo.runs["run_2"] = &domain.SettlementRun{ID: "run_2", TenantID: "tn_1", Status: domain.StatusSettled}
	uc := newUsecase(runRepo, &fakeOutboxRepo{})

	dashboard, err := uc.GetDashboard(context.Background(), "tn_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dashboard[domain.StatusOpen] != 1 {
		t.Errorf("expected 1 open run, got %d", dashboard[domain.StatusOpen])
	}
	if dashboard[domain.StatusSettled] != 1 {
		t.Errorf("expected 1 settled run, got %d", dashboard[domain.StatusSettled])
	}
}
