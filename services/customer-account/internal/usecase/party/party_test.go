package party

import (
	"context"
	"errors"
	"testing"

	"zoikonex/customer-account/internal/domain/party"
)

func validCreateInput() CreatePartyInput {
	return CreatePartyInput{
		ID:                  "party_1",
		TenantID:            "tn_1",
		BrandID:             "brand_1",
		PartyType:           party.TypeIndividual,
		PIIToken:            "pii_tok_1",
		DataResidencyRegion: "us-east",
		JurisdictionCode:    "US",
		CausationID:         "cau_1",
		CorrelationID:       "cor_1",
		TraceID:             "trace_1",
		SourceSystem:        "customer-account",
		CreatedBy:           "user_1",
	}
}

func TestPartyUsecase_CreateParty(t *testing.T) {
	t.Run("creates party and writes outbox event", func(t *testing.T) {
		repo := newFakePartyRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		created, err := uc.CreateParty(context.Background(), validCreateInput())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if created.Status != party.StatusActive {
			t.Errorf("expected status %s, got %s", party.StatusActive, created.Status)
		}

		stored, _ := repo.GetByID(context.Background(), "tn_1", "party_1")
		if stored == nil {
			t.Fatalf("expected party to be persisted")
		}
		if len(outboxRepo.messages) != 1 {
			t.Fatalf("expected 1 outbox message, got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[0].EventType != "customer.party.created.v1" {
			t.Errorf("unexpected event type %s", outboxRepo.messages[0].EventType)
		}
	})

	t.Run("missing pii token is rejected before persistence", func(t *testing.T) {
		repo := newFakePartyRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		in := validCreateInput()
		in.PIIToken = ""

		_, err := uc.CreateParty(context.Background(), in)
		if !errors.Is(err, party.ErrMissingPIIToken) {
			t.Fatalf("expected ErrMissingPIIToken, got %v", err)
		}
		if len(repo.parties) != 0 {
			t.Errorf("expected no party persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})

	t.Run("invalid party type is rejected before persistence", func(t *testing.T) {
		repo := newFakePartyRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		in := validCreateInput()
		in.PartyType = "NOT_A_TYPE"

		_, err := uc.CreateParty(context.Background(), in)
		if !errors.Is(err, party.ErrInvalidPartyType) {
			t.Fatalf("expected ErrInvalidPartyType, got %v", err)
		}
		if len(repo.parties) != 0 {
			t.Errorf("expected no party persisted on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakePartyRepo()
		repo.createErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.CreateParty(context.Background(), validCreateInput())
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestPartyUsecase_UpdatePIIToken(t *testing.T) {
	t.Run("replaces the pii token", func(t *testing.T) {
		repo := newFakePartyRepo()
		repo.parties["party_1"] = &party.Party{PartyID: "party_1", TenantID: "tn_1", Status: party.StatusActive, PIIToken: "old_tok", Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		updated, err := uc.UpdatePIIToken(context.Background(), "tn_1", "party_1", "new_tok", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if updated.PIIToken != "new_tok" {
			t.Errorf("expected token new_tok, got %s", updated.PIIToken)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "party_1")
		if stored.PIIToken != "new_tok" {
			t.Errorf("expected persisted token new_tok, got %s", stored.PIIToken)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "customer.party.pii_token_updated.v1" {
			t.Errorf("expected customer.party.pii_token_updated.v1 outbox event")
		}
	})

	t.Run("empty token is rejected and not persisted", func(t *testing.T) {
		repo := newFakePartyRepo()
		repo.parties["party_1"] = &party.Party{PartyID: "party_1", TenantID: "tn_1", Status: party.StatusActive, PIIToken: "old_tok", Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.UpdatePIIToken(context.Background(), "tn_1", "party_1", "", "cau_1", "user_1")
		if !errors.Is(err, party.ErrMissingPIIToken) {
			t.Fatalf("expected ErrMissingPIIToken, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on validation failure")
		}
	})

	t.Run("errors when party does not exist", func(t *testing.T) {
		repo := newFakePartyRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.UpdatePIIToken(context.Background(), "tn_1", "does_not_exist", "new_tok", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing party")
		}
	})
}

func TestPartyUsecase_SuspendParty(t *testing.T) {
	t.Run("suspends an active party", func(t *testing.T) {
		repo := newFakePartyRepo()
		repo.parties["party_1"] = &party.Party{PartyID: "party_1", TenantID: "tn_1", Status: party.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		updated, err := uc.SuspendParty(context.Background(), "tn_1", "party_1", "fraud suspected", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if updated.Status != party.StatusSuspended {
			t.Errorf("expected status %s, got %s", party.StatusSuspended, updated.Status)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "party_1")
		if stored.Status != party.StatusSuspended {
			t.Errorf("expected persisted status %s, got %s", party.StatusSuspended, stored.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "customer.party.suspended.v1" {
			t.Errorf("expected customer.party.suspended.v1 outbox event")
		}
	})

	t.Run("cannot suspend a party that is not active", func(t *testing.T) {
		repo := newFakePartyRepo()
		repo.parties["party_1"] = &party.Party{PartyID: "party_1", TenantID: "tn_1", Status: party.StatusSuspended, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.SuspendParty(context.Background(), "tn_1", "party_1", "reason", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for illegal transition")
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})

	t.Run("errors when party does not exist", func(t *testing.T) {
		repo := newFakePartyRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.SuspendParty(context.Background(), "tn_1", "does_not_exist", "reason", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing party")
		}
	})
}

func TestPartyUsecase_ReactivateParty(t *testing.T) {
	t.Run("reactivates a suspended party", func(t *testing.T) {
		repo := newFakePartyRepo()
		repo.parties["party_1"] = &party.Party{PartyID: "party_1", TenantID: "tn_1", Status: party.StatusSuspended, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		updated, err := uc.ReactivateParty(context.Background(), "tn_1", "party_1", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if updated.Status != party.StatusActive {
			t.Errorf("expected status %s, got %s", party.StatusActive, updated.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "customer.party.reactivated.v1" {
			t.Errorf("expected customer.party.reactivated.v1 outbox event")
		}
	})

	t.Run("cannot reactivate a party that is not suspended", func(t *testing.T) {
		repo := newFakePartyRepo()
		repo.parties["party_1"] = &party.Party{PartyID: "party_1", TenantID: "tn_1", Status: party.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.ReactivateParty(context.Background(), "tn_1", "party_1", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for illegal transition")
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})

	t.Run("errors when party does not exist", func(t *testing.T) {
		repo := newFakePartyRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewPartyUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.ReactivateParty(context.Background(), "tn_1", "does_not_exist", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing party")
		}
	})
}

func TestPartyUsecase_GetParty(t *testing.T) {
	t.Run("returns persisted party", func(t *testing.T) {
		repo := newFakePartyRepo()
		repo.parties["party_1"] = &party.Party{PartyID: "party_1", TenantID: "tn_1", Status: party.StatusActive}
		uc := NewPartyUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		got, err := uc.GetParty(context.Background(), "tn_1", "party_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.PartyID != "party_1" {
			t.Errorf("expected party_1, got %s", got.PartyID)
		}
	})

	t.Run("errors when party does not exist", func(t *testing.T) {
		repo := newFakePartyRepo()
		uc := NewPartyUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.GetParty(context.Background(), "tn_1", "does_not_exist")
		if err == nil {
			t.Fatalf("expected error for missing party")
		}
	})
}
