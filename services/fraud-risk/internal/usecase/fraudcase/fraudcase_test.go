package fraudcase

import (
	"context"
	"errors"
	"testing"

	domainfraudcase "zoikonex/fraud-risk/internal/domain/fraudcase"
)

func TestFraudCaseUsecase_OpenCase(t *testing.T) {
	t.Run("opens case and writes outbox event", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		created, err := uc.OpenCase(context.Background(), "tn_1", "brand_1", domainfraudcase.CaseTypeUsageAbuse, "desc", 50, "cust_1", "sub_1", "acc_1", "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if created.Status != domainfraudcase.StatusOpen {
			t.Errorf("expected status %s, got %s", domainfraudcase.StatusOpen, created.Status)
		}
		if len(repo.cases) != 1 {
			t.Fatalf("expected 1 case persisted, got %d", len(repo.cases))
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "CaseOpened" {
			t.Errorf("expected CaseOpened outbox event")
		}
	})

	t.Run("invalid case type is rejected before persistence", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.OpenCase(context.Background(), "tn_1", "brand_1", "NOT_A_TYPE", "desc", 50, "cust_1", "sub_1", "acc_1", "")
		if !errors.Is(err, domainfraudcase.ErrInvalidCaseType) {
			t.Fatalf("expected ErrInvalidCaseType, got %v", err)
		}
		if len(repo.cases) != 0 {
			t.Errorf("expected no case persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})

	t.Run("invalid risk score is rejected before persistence", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.OpenCase(context.Background(), "tn_1", "brand_1", domainfraudcase.CaseTypeUsageAbuse, "desc", 999, "cust_1", "sub_1", "acc_1", "")
		if !errors.Is(err, domainfraudcase.ErrInvalidRiskScore) {
			t.Fatalf("expected ErrInvalidRiskScore, got %v", err)
		}
		if len(repo.cases) != 0 {
			t.Errorf("expected no case persisted on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.createErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.OpenCase(context.Background(), "tn_1", "brand_1", domainfraudcase.CaseTypeUsageAbuse, "desc", 50, "cust_1", "sub_1", "acc_1", "")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestFraudCaseUsecase_GetCase(t *testing.T) {
	t.Run("returns persisted case", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusOpen}
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		got, err := uc.GetCase(context.Background(), "tn_1", "case_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != "case_1" {
			t.Errorf("expected case_1, got %s", got.ID)
		}
	})

	t.Run("returns ErrCaseNotFound when case does not exist", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.GetCase(context.Background(), "tn_1", "does_not_exist")
		if !errors.Is(err, domainfraudcase.ErrCaseNotFound) {
			t.Fatalf("expected ErrCaseNotFound, got %v", err)
		}
	})

	t.Run("repository failure propagates", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.getErr = errors.New("db unavailable")
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.GetCase(context.Background(), "tn_1", "case_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
	})
}

func TestFraudCaseUsecase_InvestigateCase(t *testing.T) {
	t.Run("moves an open case to investigating", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusOpen}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.InvestigateCase(context.Background(), "tn_1", "case_1", "agent_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "case_1")
		if stored.Status != domainfraudcase.StatusInvestigating {
			t.Errorf("expected status %s, got %s", domainfraudcase.StatusInvestigating, stored.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "CaseInvestigating" {
			t.Errorf("expected CaseInvestigating outbox event")
		}
	})

	t.Run("errors when case does not exist", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.InvestigateCase(context.Background(), "tn_1", "does_not_exist", "agent_1", "user_1")
		if !errors.Is(err, domainfraudcase.ErrCaseNotFound) {
			t.Fatalf("expected ErrCaseNotFound, got %v", err)
		}
	})

	t.Run("illegal transition is rejected and not persisted", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusClosed}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.InvestigateCase(context.Background(), "tn_1", "case_1", "agent_1", "user_1")
		if !errors.Is(err, domainfraudcase.ErrInvalidCaseState) {
			t.Fatalf("expected ErrInvalidCaseState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestFraudCaseUsecase_EscalateCase(t *testing.T) {
	t.Run("escalates an open case", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusOpen}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.EscalateCase(context.Background(), "tn_1", "case_1", "high velocity", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "case_1")
		if stored.Status != domainfraudcase.StatusEscalated {
			t.Errorf("expected status %s, got %s", domainfraudcase.StatusEscalated, stored.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "CaseEscalated" {
			t.Errorf("expected CaseEscalated outbox event")
		}
	})

	t.Run("illegal transition from a resolved case is rejected", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusResolved}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.EscalateCase(context.Background(), "tn_1", "case_1", "reason", "user_1")
		if !errors.Is(err, domainfraudcase.ErrInvalidCaseState) {
			t.Fatalf("expected ErrInvalidCaseState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})

	t.Run("errors when case does not exist", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.EscalateCase(context.Background(), "tn_1", "does_not_exist", "reason", "user_1")
		if !errors.Is(err, domainfraudcase.ErrCaseNotFound) {
			t.Fatalf("expected ErrCaseNotFound, got %v", err)
		}
	})
}

func TestFraudCaseUsecase_ResolveCase(t *testing.T) {
	t.Run("resolves an investigating case", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusInvestigating}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.ResolveCase(context.Background(), "tn_1", "case_1", "confirmed fraud", "suspend account", "user_1", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "case_1")
		if stored.Status != domainfraudcase.StatusResolved {
			t.Errorf("expected status %s, got %s", domainfraudcase.StatusResolved, stored.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "CaseResolved" {
			t.Errorf("expected CaseResolved outbox event")
		}
	})

	t.Run("illegal transition from an open case is rejected", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusOpen}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.ResolveCase(context.Background(), "tn_1", "case_1", "notes", "action", "user_1", nil)
		if !errors.Is(err, domainfraudcase.ErrInvalidCaseState) {
			t.Fatalf("expected ErrInvalidCaseState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestFraudCaseUsecase_MarkFalsePositive(t *testing.T) {
	t.Run("marks an open case as a false positive", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusOpen}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.MarkFalsePositive(context.Background(), "tn_1", "case_1", "no fraud found", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "case_1")
		if stored.Status != domainfraudcase.StatusFalsePositive {
			t.Errorf("expected status %s, got %s", domainfraudcase.StatusFalsePositive, stored.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "CaseMarkedFalsePositive" {
			t.Errorf("expected CaseMarkedFalsePositive outbox event")
		}
	})

	t.Run("illegal transition from a closed case is rejected", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusClosed}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.MarkFalsePositive(context.Background(), "tn_1", "case_1", "reason", "user_1")
		if !errors.Is(err, domainfraudcase.ErrInvalidCaseState) {
			t.Fatalf("expected ErrInvalidCaseState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestFraudCaseUsecase_CloseCase(t *testing.T) {
	t.Run("closes a resolved case", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusResolved}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.CloseCase(context.Background(), "tn_1", "case_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "case_1")
		if stored.Status != domainfraudcase.StatusClosed {
			t.Errorf("expected status %s, got %s", domainfraudcase.StatusClosed, stored.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "CaseClosed" {
			t.Errorf("expected CaseClosed outbox event")
		}
	})

	t.Run("cannot close an already closed case", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusClosed}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.CloseCase(context.Background(), "tn_1", "case_1", "user_1")
		if !errors.Is(err, domainfraudcase.ErrInvalidCaseState) {
			t.Fatalf("expected ErrInvalidCaseState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})

	t.Run("errors when case does not exist", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.CloseCase(context.Background(), "tn_1", "does_not_exist", "user_1")
		if !errors.Is(err, domainfraudcase.ErrCaseNotFound) {
			t.Fatalf("expected ErrCaseNotFound, got %v", err)
		}
	})
}

func TestFraudCaseUsecase_UpdateRiskScore(t *testing.T) {
	t.Run("updates the risk score of an open case", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusOpen, CaseType: domainfraudcase.CaseTypeUsageAbuse}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.UpdateRiskScore(context.Background(), "tn_1", "case_1", 95, "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "case_1")
		if stored.RiskScore != 95 {
			t.Errorf("expected risk score 95, got %d", stored.RiskScore)
		}
		if stored.RiskLevel != domainfraudcase.RiskLevelCritical {
			t.Errorf("expected risk level %s, got %s", domainfraudcase.RiskLevelCritical, stored.RiskLevel)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "CaseRiskScoreUpdated" {
			t.Errorf("expected CaseRiskScoreUpdated outbox event")
		}
	})

	t.Run("rejects an out-of-range score and does not persist", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusOpen}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.UpdateRiskScore(context.Background(), "tn_1", "case_1", 500, "user_1")
		if !errors.Is(err, domainfraudcase.ErrInvalidRiskScore) {
			t.Fatalf("expected ErrInvalidRiskScore, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on validation failure")
		}
	})

	t.Run("rejects updates on a closed case", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusClosed}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudCaseUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.UpdateRiskScore(context.Background(), "tn_1", "case_1", 50, "user_1")
		if !errors.Is(err, domainfraudcase.ErrInvalidCaseState) {
			t.Fatalf("expected ErrInvalidCaseState, got %v", err)
		}
	})
}

func TestFraudCaseUsecase_ListCases(t *testing.T) {
	t.Run("lists cases for a tenant", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1"}
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		got, _, err := uc.ListCases(context.Background(), "tn_1", "", "", "", 10, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 case, got %d", len(got))
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, _, err := uc.ListCases(context.Background(), "", "", "", "", 10, "")
		if err == nil {
			t.Fatalf("expected error for missing tenant ID")
		}
	})
}

func TestFraudCaseUsecase_ListByCustomer(t *testing.T) {
	t.Run("lists cases for a customer", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", CustomerID: "cust_1"}
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		got, err := uc.ListByCustomer(context.Background(), "tn_1", "cust_1", 10)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 case, got %d", len(got))
		}
	})

	t.Run("rejects missing customer ID", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.ListByCustomer(context.Background(), "tn_1", "", 10)
		if err == nil {
			t.Fatalf("expected error for missing customer ID")
		}
	})
}

func TestFraudCaseUsecase_GetDashboard(t *testing.T) {
	t.Run("returns counts by status", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		repo.cases["case_1"] = &domainfraudcase.FraudCase{ID: "case_1", TenantID: "tn_1", Status: domainfraudcase.StatusOpen}
		repo.cases["case_2"] = &domainfraudcase.FraudCase{ID: "case_2", TenantID: "tn_1", Status: domainfraudcase.StatusOpen}
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		got, err := uc.GetDashboard(context.Background(), "tn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got[domainfraudcase.StatusOpen] != 2 {
			t.Errorf("expected 2 open cases, got %d", got[domainfraudcase.StatusOpen])
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		repo := newFakeFraudCaseRepo()
		uc := NewFraudCaseUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.GetDashboard(context.Background(), "")
		if err == nil {
			t.Fatalf("expected error for missing tenant ID")
		}
	})
}
