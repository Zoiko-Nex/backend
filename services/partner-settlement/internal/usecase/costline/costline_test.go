package costline

import (
	"context"
	"errors"
	"strings"
	"testing"

	domain "zoikonex/partner-settlement/internal/domain/costline"
	"zoikonex/partner-settlement/internal/usecase/evidence"
	"zoikonex/partner-settlement/internal/usecase/evidence/evidencetest"
)

// requireEvidence checks the action reached the ledger, its id was stamped on
// the cost line, and the last event carries it.
func requireEvidence(t *testing.T, l *evidencetest.Ledger, outboxRepo *fakeOutboxRepo, lineID, evidenceType string) {
	t.Helper()
	types := l.EventTypes()
	if len(types) != 1 || types[0] != evidenceType {
		t.Fatalf("ledger got %v, want [%s]", types, evidenceType)
	}
	id := l.Stamped[evidence.AggregatePartnerCostLine+"/"+lineID]
	if id == "" {
		t.Fatal("evidence id not stamped on the cost line")
	}
	last := outboxRepo.messages[len(outboxRepo.messages)-1]
	if !strings.Contains(last.PayloadJSON, `"evidence_id":"`+id+`"`) {
		t.Fatalf("event does not carry evidence_id %s: %s", id, last.PayloadJSON)
	}
}

func TestCostLineUsecase_RecordCostLine(t *testing.T) {
	t.Run("records a cost line and writes event + evidence outbox entries", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		outboxRepo := &fakeOutboxRepo{}
		ledger := evidencetest.New()
		uc := NewCostLineUsecase(repo, outboxRepo, &fakeTxManager{}, ledger.Recorder())

		cl, err := uc.RecordCostLine(context.Background(), "tn_1", "brand_1", "partner_1", "Partner One", "charge_1",
			domain.SettlementTypeWholesaleCost, 10000, nil, nil, "USD", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cl.Status != domain.StatusActive {
			t.Errorf("expected status %s, got %s", domain.StatusActive, cl.Status)
		}

		stored, _ := repo.GetByID(context.Background(), "tn_1", cl.ID)
		if stored == nil {
			t.Fatalf("expected cost line to be persisted")
		}
		if repo.createCalls != 1 {
			t.Errorf("expected 1 create call, got %d", repo.createCalls)
		}

		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "settlement.partner_cost.recorded.v1" {
			t.Fatalf("want one settlement.partner_cost.recorded.v1 event, got %+v", outboxRepo.messages)
		}
		requireEvidence(t, ledger, outboxRepo, cl.ID, "evidence.partner_cost.recorded.v1")
	})

	t.Run("invalid settlement type is rejected before persistence", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		outboxRepo := &fakeOutboxRepo{}
		ledger := evidencetest.New()
		uc := NewCostLineUsecase(repo, outboxRepo, &fakeTxManager{}, ledger.Recorder())

		_, err := uc.RecordCostLine(context.Background(), "tn_1", "brand_1", "partner_1", "Partner One", "charge_1",
			"NOT_A_TYPE", 10000, nil, nil, "USD", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidSettlementType) {
			t.Fatalf("expected ErrInvalidSettlementType, got %v", err)
		}
		if repo.createCalls != 0 {
			t.Errorf("expected no create call on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox messages on validation failure")
		}
	})

	t.Run("negative cost amount is rejected before persistence", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		outboxRepo := &fakeOutboxRepo{}
		ledger := evidencetest.New()
		uc := NewCostLineUsecase(repo, outboxRepo, &fakeTxManager{}, ledger.Recorder())

		_, err := uc.RecordCostLine(context.Background(), "tn_1", "brand_1", "partner_1", "Partner One", "charge_1",
			domain.SettlementTypeWholesaleCost, -500, nil, nil, "USD", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidAmount) {
			t.Fatalf("expected ErrInvalidAmount, got %v", err)
		}
		if repo.createCalls != 0 {
			t.Errorf("expected no create call on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox messages on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox writes", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		repo.createErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		ledger := evidencetest.New()
		uc := NewCostLineUsecase(repo, outboxRepo, &fakeTxManager{}, ledger.Recorder())

		_, err := uc.RecordCostLine(context.Background(), "tn_1", "brand_1", "partner_1", "Partner One", "charge_1",
			domain.SettlementTypeWholesaleCost, 10000, nil, nil, "USD", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox messages when persistence fails")
		}
	})
}

func TestCostLineUsecase_ReverseCostLine(t *testing.T) {
	seedActiveLine := func(repo *fakeCostLineRepo) {
		cl := &domain.PartnerCostLine{}
		if _, err := cl.Record("cl_1", "tn_1", "brand_1", "partner_1", "Partner One", "charge_1",
			domain.SettlementTypeWholesaleCost, 10000, nil, nil, "USD", "rp_1", "2026-06", "", "", nil, "pv_1", "user_1"); err != nil {
			panic(err)
		}
		repo.lines[cl.ID] = cl
	}

	t.Run("reverses an active cost line and marks original REVERSED", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		seedActiveLine(repo)
		outboxRepo := &fakeOutboxRepo{}
		ledger := evidencetest.New()
		uc := NewCostLineUsecase(repo, outboxRepo, &fakeTxManager{}, ledger.Recorder())

		reversal, err := uc.ReverseCostLine(context.Background(), "tn_1", "cl_1", "duplicate charge", "user_2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if reversal.CostAmountMinorUnits != -10000 {
			t.Errorf("expected reversal amount -10000, got %d", reversal.CostAmountMinorUnits)
		}

		original, _ := repo.GetByID(context.Background(), "tn_1", "cl_1")
		if original.Status != domain.StatusReversed {
			t.Errorf("expected original status REVERSED, got %s", original.Status)
		}
		storedReversal, _ := repo.GetByID(context.Background(), "tn_1", reversal.ID)
		if storedReversal == nil {
			t.Fatalf("expected reversal line to be persisted")
		}

		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "settlement.partner_cost.reversed.v1" {
			t.Errorf("expected settlement.partner_cost.reversed.v1 outbox event, got %+v", outboxRepo.messages)
		}
		requireEvidence(t, ledger, outboxRepo, reversal.ID, "evidence.partner_cost.reversed.v1")
	})

	t.Run("errors when cost line does not exist", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		outboxRepo := &fakeOutboxRepo{}
		ledger := evidencetest.New()
		uc := NewCostLineUsecase(repo, outboxRepo, &fakeTxManager{}, ledger.Recorder())

		_, err := uc.ReverseCostLine(context.Background(), "tn_1", "does_not_exist", "reason", "user_2")
		if !errors.Is(err, domain.ErrCostLineNotFound) {
			t.Fatalf("expected ErrCostLineNotFound, got %v", err)
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox messages when cost line is missing")
		}
	})

	t.Run("cannot reverse an already reversed cost line, and nothing is persisted", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		seedActiveLine(repo)
		outboxRepo := &fakeOutboxRepo{}
		ledger := evidencetest.New()
		uc := NewCostLineUsecase(repo, outboxRepo, &fakeTxManager{}, ledger.Recorder())

		if _, err := uc.ReverseCostLine(context.Background(), "tn_1", "cl_1", "first reversal", "user_2"); err != nil {
			t.Fatalf("setup: unexpected error: %v", err)
		}
		createCallsAfterFirst := repo.createCalls
		outboxCountAfterFirst := len(outboxRepo.messages)

		_, err := uc.ReverseCostLine(context.Background(), "tn_1", "cl_1", "second reversal", "user_3")
		if !errors.Is(err, domain.ErrAlreadyReversed) {
			t.Fatalf("expected ErrAlreadyReversed, got %v", err)
		}
		if repo.createCalls != createCallsAfterFirst {
			t.Errorf("expected no additional create call on illegal reversal")
		}
		if len(outboxRepo.messages) != outboxCountAfterFirst {
			t.Errorf("expected no additional outbox messages on illegal reversal")
		}
	})

	t.Run("repository failure on GetByID propagates", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		repo.getErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		ledger := evidencetest.New()
		uc := NewCostLineUsecase(repo, outboxRepo, &fakeTxManager{}, ledger.Recorder())

		_, err := uc.ReverseCostLine(context.Background(), "tn_1", "cl_1", "reason", "user_2")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox messages when repository fails")
		}
	})
}

func TestCostLineUsecase_GetCostLine(t *testing.T) {
	t.Run("returns persisted cost line", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		repo.lines["cl_1"] = &domain.PartnerCostLine{ID: "cl_1", TenantID: "tn_1", Status: domain.StatusActive}
		uc := NewCostLineUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

		got, err := uc.GetCostLine(context.Background(), "tn_1", "cl_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != "cl_1" {
			t.Errorf("expected cl_1, got %s", got.ID)
		}
	})

	t.Run("errors when cost line does not exist", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		uc := NewCostLineUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

		_, err := uc.GetCostLine(context.Background(), "tn_1", "does_not_exist")
		if !errors.Is(err, domain.ErrCostLineNotFound) {
			t.Fatalf("expected ErrCostLineNotFound, got %v", err)
		}
	})
}

func TestCostLineUsecase_ListCostLines(t *testing.T) {
	repo := newFakeCostLineRepo()
	repo.lines["cl_1"] = &domain.PartnerCostLine{ID: "cl_1", TenantID: "tn_1"}
	repo.lines["cl_2"] = &domain.PartnerCostLine{ID: "cl_2", TenantID: "tn_2"}
	uc := NewCostLineUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

	got, _, err := uc.ListCostLines(context.Background(), "tn_1", "", "", "", 10, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 cost line, got %d", len(got))
	}
}

func TestCostLineUsecase_SumByPartner(t *testing.T) {
	t.Run("sums cost lines for a partner", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		repo.lines["cl_1"] = &domain.PartnerCostLine{ID: "cl_1", TenantID: "tn_1", PartnerID: "partner_1", CurrencyCode: "USD", CostAmountMinorUnits: 5000}
		repo.lines["cl_2"] = &domain.PartnerCostLine{ID: "cl_2", TenantID: "tn_1", PartnerID: "partner_1", CurrencyCode: "USD", CostAmountMinorUnits: 3000}
		uc := NewCostLineUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

		total, err := uc.SumByPartner(context.Background(), "tn_1", "partner_1", "USD")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if total != 8000 {
			t.Errorf("expected total 8000, got %d", total)
		}
	})

	t.Run("repository failure propagates", func(t *testing.T) {
		repo := newFakeCostLineRepo()
		repo.sumErr = errors.New("db unavailable")
		uc := NewCostLineUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

		_, err := uc.SumByPartner(context.Background(), "tn_1", "partner_1", "USD")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
	})
}

func TestCostLineUsecase_SumBySettlementType(t *testing.T) {
	repo := newFakeCostLineRepo()
	repo.lines["cl_1"] = &domain.PartnerCostLine{ID: "cl_1", TenantID: "tn_1", CurrencyCode: "USD", SettlementType: domain.SettlementTypeCommission, CostAmountMinorUnits: 1000}
	repo.lines["cl_2"] = &domain.PartnerCostLine{ID: "cl_2", TenantID: "tn_1", CurrencyCode: "USD", SettlementType: domain.SettlementTypeCommission, CostAmountMinorUnits: 500}
	uc := NewCostLineUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, evidencetest.New().Recorder())

	sums, err := uc.SumBySettlementType(context.Background(), "tn_1", "USD")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sums[domain.SettlementTypeCommission] != 1500 {
		t.Errorf("expected commission sum 1500, got %d", sums[domain.SettlementTypeCommission])
	}
}
