package party

import (
	"errors"
	"testing"
)

func TestParty_Create(t *testing.T) {
	t.Run("creates a valid party", func(t *testing.T) {
		p := &Party{}
		event, err := p.Create("party_1", "tn_1", "brand_1", TypeIndividual, "pii_tok_1",
			"us-east", "US", "cau_1", "cor_1", "trace_1", "customer-account", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.Status != StatusActive {
			t.Errorf("expected status %s, got %s", StatusActive, p.Status)
		}
		if event.EventType != "customer.party.created.v1" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing pii token", func(t *testing.T) {
		p := &Party{}
		_, err := p.Create("party_1", "tn_1", "brand_1", TypeIndividual, "",
			"us-east", "US", "cau_1", "cor_1", "trace_1", "customer-account", "user_1")
		if !errors.Is(err, ErrMissingPIIToken) {
			t.Fatalf("expected ErrMissingPIIToken, got %v", err)
		}
	})

	t.Run("rejects invalid party type", func(t *testing.T) {
		p := &Party{}
		_, err := p.Create("party_1", "tn_1", "brand_1", "NOT_A_TYPE", "pii_tok_1",
			"us-east", "US", "cau_1", "cor_1", "trace_1", "customer-account", "user_1")
		if !errors.Is(err, ErrInvalidPartyType) {
			t.Fatalf("expected ErrInvalidPartyType, got %v", err)
		}
	})
}

func TestParty_UpdatePIIToken(t *testing.T) {
	t.Run("updates token successfully", func(t *testing.T) {
		p := &Party{PIIToken: "old_tok", Version: 1}
		event, err := p.UpdatePIIToken("new_tok", "c", "u")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.PIIToken != "new_tok" {
			t.Errorf("expected token updated, got %s", p.PIIToken)
		}
		if event.PIIToken != "new_tok" {
			t.Errorf("expected event to carry new token")
		}
	})

	t.Run("rejects empty token", func(t *testing.T) {
		p := &Party{PIIToken: "old_tok", Version: 1}
		_, err := p.UpdatePIIToken("", "c", "u")
		if !errors.Is(err, ErrMissingPIIToken) {
			t.Fatalf("expected ErrMissingPIIToken, got %v", err)
		}
	})
}

func TestParty_SuspendAndReactivate(t *testing.T) {
	t.Run("suspends an active party", func(t *testing.T) {
		p := &Party{Status: StatusActive, Version: 1}
		event, err := p.Suspend("c", "reason", "u")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.Status != StatusSuspended {
			t.Errorf("expected status %s, got %s", StatusSuspended, p.Status)
		}
		if event.EventType != "customer.party.suspended.v1" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("cannot suspend a non-active party", func(t *testing.T) {
		p := &Party{Status: StatusSuspended, Version: 1}
		_, err := p.Suspend("c", "reason", "u")
		if err == nil {
			t.Fatalf("expected error suspending a non-active party")
		}
	})

	t.Run("reactivates a suspended party", func(t *testing.T) {
		p := &Party{Status: StatusSuspended, Version: 1}
		event, err := p.Reactivate("c", "u")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.Status != StatusActive {
			t.Errorf("expected status %s, got %s", StatusActive, p.Status)
		}
		if event.EventType != "customer.party.reactivated.v1" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("cannot reactivate a non-suspended party", func(t *testing.T) {
		p := &Party{Status: StatusActive, Version: 1}
		_, err := p.Reactivate("c", "u")
		if err == nil {
			t.Fatalf("expected error reactivating a non-suspended party")
		}
	})
}

func TestParty_MarkErased(t *testing.T) {
	p := &Party{Status: StatusActive, PIIToken: "tok_1", Version: 1}
	event, err := p.MarkErased("c", "u")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.Status != StatusInactive {
		t.Errorf("expected status %s, got %s", StatusInactive, p.Status)
	}
	if event.EventType != "customer.party.erased.v1" {
		t.Errorf("unexpected event type %s", event.EventType)
	}
}
