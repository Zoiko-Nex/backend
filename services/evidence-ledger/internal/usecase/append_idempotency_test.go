package usecase

import (
	"context"
	"errors"
	"testing"

	"zoikonex/evidence-ledger/internal/domain/evidence"
)

// Idempotent append by event_id (issue #68): a producer that retries the same
// fact under the same event_id must get the record it already has, never a
// second record in the chain.

func appendWithEventID(eventID string) *AppendInput {
	in := validAppendInput()
	in.EventID = eventID
	return in
}

func TestAppend_SameEventIDAndPayloadReturnsTheExistingRecord(t *testing.T) {
	repo := newFakeRepository()
	uc := NewAppendUseCase(repo, &fakeSigner{keyID: "key-v1"}, &fakeTxManager{})
	const eventID = "5f1c2d3e-0000-5000-8000-000000000001"

	first, err := uc.Execute(context.Background(), appendWithEventID(eventID))
	if err != nil {
		t.Fatalf("first append: %v", err)
	}
	second, err := uc.Execute(context.Background(), appendWithEventID(eventID))
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if len(repo.records) != 1 {
		t.Fatalf("retry wrote a second record: %d records", len(repo.records))
	}
	if second.EvidenceID != first.EvidenceID || second.ChainSequence != first.ChainSequence || second.PayloadHash != first.PayloadHash {
		t.Errorf("retry returned %+v, want the original %+v", second, first)
	}
	if first.Replayed || !second.Replayed {
		t.Errorf("Replayed = %v/%v, want false/true", first.Replayed, second.Replayed)
	}
}

func TestAppend_SameEventIDDifferentPayloadIsAConflict(t *testing.T) {
	repo := newFakeRepository()
	uc := NewAppendUseCase(repo, &fakeSigner{keyID: "key-v1"}, &fakeTxManager{})
	const eventID = "5f1c2d3e-0000-5000-8000-000000000002"
	if _, err := uc.Execute(context.Background(), appendWithEventID(eventID)); err != nil {
		t.Fatal(err)
	}
	changed := appendWithEventID(eventID)
	changed.Payload = map[string]any{"amount_minor_units": int64(1), "currency_code": "USD"}
	if _, err := uc.Execute(context.Background(), changed); !errors.Is(err, evidence.ErrEventIDConflict) {
		t.Fatalf("err = %v, want ErrEventIDConflict", err)
	}
	otherAggregate := appendWithEventID(eventID)
	otherAggregate.AggregateID = "11111111-1111-4111-8111-111111111111"
	if _, err := uc.Execute(context.Background(), otherAggregate); !errors.Is(err, evidence.ErrEventIDConflict) {
		t.Fatalf("other aggregate: err = %v, want ErrEventIDConflict", err)
	}
	if len(repo.records) != 1 {
		t.Fatalf("a conflicting append was written: %d records", len(repo.records))
	}
}

func TestAppend_EventIDIsScopedToTenantAndProducer(t *testing.T) {
	repo := newFakeRepository()
	uc := NewAppendUseCase(repo, &fakeSigner{keyID: "key-v1"}, &fakeTxManager{})
	const eventID = "5f1c2d3e-0000-5000-8000-000000000003"
	if _, err := uc.Execute(context.Background(), appendWithEventID(eventID)); err != nil {
		t.Fatal(err)
	}
	otherProducer := appendWithEventID(eventID)
	otherProducer.ProducerService = "payments"
	if _, err := uc.Execute(context.Background(), otherProducer); err != nil {
		t.Fatalf("other producer: %v", err)
	}
	otherTenant := appendWithEventID(eventID)
	otherTenant.TenantID = "tn_other"
	if _, err := uc.Execute(context.Background(), otherTenant); err != nil {
		t.Fatalf("other tenant: %v", err)
	}
	if len(repo.records) != 3 {
		t.Fatalf("records = %d, want 3 (dedupe is per tenant and producer)", len(repo.records))
	}
}

func TestAppend_WithoutEventIDStillAppendsEveryTime(t *testing.T) {
	repo := newFakeRepository()
	uc := NewAppendUseCase(repo, &fakeSigner{keyID: "key-v1"}, &fakeTxManager{})
	for i := 0; i < 2; i++ {
		if _, err := uc.Execute(context.Background(), validAppendInput()); err != nil {
			t.Fatal(err)
		}
	}
	if len(repo.records) != 2 {
		t.Fatalf("records = %d, want 2: producers that send no event_id are unaffected", len(repo.records))
	}
}
