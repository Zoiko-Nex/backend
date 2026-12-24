package dispute

import (
	"context"
	"errors"
	"strings"
	"testing"

	domain "zoikonex/partner-settlement/internal/domain/dispute"
	"zoikonex/partner-settlement/internal/usecase/evidence"
	"zoikonex/partner-settlement/internal/usecase/evidence/evidencetest"
)

func TestDisputeUsecase_OpenDispute(t *testing.T) {
	t.Run("opens a dispute and writes outbox event", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		d, err := uc.OpenDispute(context.Background(), "tn_1", "brand_1", "run_1", "partner_1", "amount mismatch", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if d.Status != domain.StatusOpen {
			t.Errorf("expected status %s, got %s", domain.StatusOpen, d.Status)
		}

		stored, _ := repo.GetByID(context.Background(), "tn_1", d.ID)
		if stored == nil {
			t.Fatalf("expected dispute to be persisted")
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "settlement.dispute.opened.v1" {
			t.Errorf("expected settlement.dispute.opened.v1 outbox event, got %+v", outboxRepo.messages)
		}
	})

	t.Run("missing reason is rejected before persistence", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		_, err := uc.OpenDispute(context.Background(), "tn_1", "brand_1", "run_1", "partner_1", "", "user_1")
		if !errors.Is(err, domain.ErrMissingReason) {
			t.Fatalf("expected ErrMissingReason, got %v", err)
		}
		if repo.createCalls != 0 {
			t.Errorf("expected no create call on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox messages on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		repo.createErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		_, err := uc.OpenDispute(context.Background(), "tn_1", "brand_1", "run_1", "partner_1", "amount mismatch", "user_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox messages when persistence fails")
		}
	})
}

func TestDisputeUsecase_InvestigateDispute(t *testing.T) {
	t.Run("moves an open dispute to under investigation", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1", Status: domain.StatusOpen, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		err := uc.InvestigateDispute(context.Background(), "tn_1", "d_1", "assignee_1", "user_2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "d_1")
		if stored.Status != domain.StatusUnderInvestigation {
			t.Errorf("expected status %s, got %s", domain.StatusUnderInvestigation, stored.Status)
		}
		if stored.AssignedTo != "assignee_1" {
			t.Errorf("expected AssignedTo assignee_1, got %s", stored.AssignedTo)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "settlement.dispute.investigating.v1" {
			t.Errorf("expected settlement.dispute.investigating.v1 outbox event")
		}
	})

	t.Run("errors when dispute does not exist", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		err := uc.InvestigateDispute(context.Background(), "tn_1", "does_not_exist", "assignee_1", "user_2")
		if !errors.Is(err, domain.ErrDisputeNotFound) {
			t.Fatalf("expected ErrDisputeNotFound, got %v", err)
		}
	})

	t.Run("illegal state transition is rejected and not persisted", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1", Status: domain.StatusResolved, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		err := uc.InvestigateDispute(context.Background(), "tn_1", "d_1", "assignee_1", "user_2")
		if !errors.Is(err, domain.ErrInvalidDisputeState) {
			t.Fatalf("expected ErrInvalidDisputeState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestDisputeUsecase_ResolveDispute(t *testing.T) {
	t.Run("resolves an open dispute with an adjustment", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1", Status: domain.StatusOpen, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		adjustment := int64(-2500)
		err := uc.ResolveDispute(context.Background(), "tn_1", "d_1", "partial credit issued", &adjustment, "USD", "user_2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "d_1")
		if stored.Status != domain.StatusResolved {
			t.Errorf("expected status %s, got %s", domain.StatusResolved, stored.Status)
		}
		if stored.AdjustmentAmountMinorUnits == nil || *stored.AdjustmentAmountMinorUnits != -2500 {
			t.Errorf("expected adjustment -2500, got %+v", stored.AdjustmentAmountMinorUnits)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "settlement.dispute.resolved.v1" {
			t.Errorf("expected settlement.dispute.resolved.v1 outbox event")
		}
	})

	t.Run("cannot resolve an already resolved dispute", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1", Status: domain.StatusResolved, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		err := uc.ResolveDispute(context.Background(), "tn_1", "d_1", "notes", nil, "", "user_2")
		if !errors.Is(err, domain.ErrInvalidDisputeState) {
			t.Fatalf("expected ErrInvalidDisputeState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestDisputeUsecase_RejectDispute(t *testing.T) {
	t.Run("rejects an open dispute", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1", Status: domain.StatusOpen, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		err := uc.RejectDispute(context.Background(), "tn_1", "d_1", "no evidence of overcharge", "user_2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "d_1")
		if stored.Status != domain.StatusRejected {
			t.Errorf("expected status %s, got %s", domain.StatusRejected, stored.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "settlement.dispute.rejected.v1" {
			t.Errorf("expected settlement.dispute.rejected.v1 outbox event")
		}
	})

	t.Run("errors when dispute does not exist", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		err := uc.RejectDispute(context.Background(), "tn_1", "does_not_exist", "notes", "user_2")
		if !errors.Is(err, domain.ErrDisputeNotFound) {
			t.Fatalf("expected ErrDisputeNotFound, got %v", err)
		}
	})
}

func TestDisputeUsecase_EscalateDispute(t *testing.T) {
	t.Run("escalates a dispute under investigation", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1", Status: domain.StatusUnderInvestigation, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		err := uc.EscalateDispute(context.Background(), "tn_1", "d_1", "user_2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "d_1")
		if stored.Status != domain.StatusEscalated {
			t.Errorf("expected status %s, got %s", domain.StatusEscalated, stored.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "settlement.dispute.escalated.v1" {
			t.Errorf("expected settlement.dispute.escalated.v1 outbox event")
		}
	})

	t.Run("cannot escalate an open dispute", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1", Status: domain.StatusOpen, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, evidencetest.New().Recorder())

		err := uc.EscalateDispute(context.Background(), "tn_1", "d_1", "user_2")
		if !errors.Is(err, domain.ErrInvalidDisputeState) {
			t.Fatalf("expected ErrInvalidDisputeState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestDisputeUsecase_GetDispute(t *testing.T) {
	t.Run("returns persisted dispute", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1", Status: domain.StatusOpen}
		uc := NewDisputeUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

		got, err := uc.GetDispute(context.Background(), "tn_1", "d_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != "d_1" {
			t.Errorf("expected d_1, got %s", got.ID)
		}
	})

	t.Run("errors when dispute does not exist", func(t *testing.T) {
		repo := newFakeDisputeRepo()
		uc := NewDisputeUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

		_, err := uc.GetDispute(context.Background(), "tn_1", "does_not_exist")
		if !errors.Is(err, domain.ErrDisputeNotFound) {
			t.Fatalf("expected ErrDisputeNotFound, got %v", err)
		}
	})
}

func TestDisputeUsecase_ListDisputes(t *testing.T) {
	repo := newFakeDisputeRepo()
	repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1"}
	repo.disputes["d_2"] = &domain.SettlementDispute{ID: "d_2", TenantID: "tn_2"}
	uc := NewDisputeUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

	got, _, err := uc.ListDisputes(context.Background(), "tn_1", "", 10, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 dispute, got %d", len(got))
	}

	repo.listErr = errors.New("db unavailable")
	_, _, err = uc.ListDisputes(context.Background(), "tn_1", "", 10, "")
	if err == nil {
		t.Fatalf("expected error from repository failure")
	}
}

func TestDisputeUsecase_ListByRun(t *testing.T) {
	repo := newFakeDisputeRepo()
	repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1", RunID: "run_1"}
	repo.disputes["d_2"] = &domain.SettlementDispute{ID: "d_2", TenantID: "tn_1", RunID: "run_2"}
	// Same run ID, another tenant: must never be returned to tn_1.
	repo.disputes["d_3"] = &domain.SettlementDispute{ID: "d_3", TenantID: "tn_2", RunID: "run_1"}
	uc := NewDisputeUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

	got, err := uc.ListByRun(context.Background(), "tn_1", "run_1", 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 || got[0].ID != "d_1" {
		t.Fatalf("expected only tn_1's dispute d_1, got %+v", got)
	}
}

func TestDisputeUsecase_GetDashboard(t *testing.T) {
	repo := newFakeDisputeRepo()
	repo.disputes["d_1"] = &domain.SettlementDispute{ID: "d_1", TenantID: "tn_1", Status: domain.StatusOpen}
	repo.disputes["d_2"] = &domain.SettlementDispute{ID: "d_2", TenantID: "tn_1", Status: domain.StatusOpen}
	repo.disputes["d_3"] = &domain.SettlementDispute{ID: "d_3", TenantID: "tn_1", Status: domain.StatusResolved}
	uc := NewDisputeUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

	dashboard, err := uc.GetDashboard(context.Background(), "tn_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dashboard[domain.StatusOpen] != 2 {
		t.Errorf("expected 2 open disputes, got %d", dashboard[domain.StatusOpen])
	}
	if dashboard[domain.StatusResolved] != 1 {
		t.Errorf("expected 1 resolved dispute, got %d", dashboard[domain.StatusResolved])
	}
}

// Every dispute action is recorded in the ledger before its event, and the
// event carries the evidence id; without the ledger nothing is done.
func TestDisputeUsecase_Evidence(t *testing.T) {
	repo := newFakeDisputeRepo()
	outboxRepo := &fakeOutboxRepo{}
	ledger := evidencetest.New()
	uc := NewDisputeUsecase(repo, outboxRepo, &fakeTxManager{}, ledger.Recorder())

	d, err := uc.OpenDispute(context.Background(), "tn_1", "brand_1", "run_1", "partner_1", "amount mismatch", "user_1")
	if err != nil {
		t.Fatal(err)
	}
	if err := uc.InvestigateDispute(context.Background(), "tn_1", d.ID, "user_2", "user_2"); err != nil {
		t.Fatal(err)
	}
	want := []string{"evidence.settlement.dispute.opened.v1", "evidence.settlement.dispute.investigating.v1"}
	if got := ledger.EventTypes(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ledger got %v, want %v", got, want)
	}
	id := ledger.Stamped[evidence.AggregateSettlementDispute+"/"+d.ID]
	last := outboxRepo.messages[len(outboxRepo.messages)-1]
	if id == "" || !strings.Contains(last.PayloadJSON, `"evidence_id":"`+id+`"`) {
		t.Fatalf("evidence id %q not stamped or not on the event: %s", id, last.PayloadJSON)
	}

	ledger.Down = true
	before := len(outboxRepo.messages)
	err = uc.RejectDispute(context.Background(), "tn_1", d.ID, "no overcharge found", "user_2")
	if !errors.Is(err, evidence.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if len(outboxRepo.messages) != before {
		t.Fatal("no event may be written without evidence")
	}
}
