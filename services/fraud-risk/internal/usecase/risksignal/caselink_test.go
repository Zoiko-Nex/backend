package risksignal

import (
	"context"
	"testing"
	"time"

	domainfraudcase "zoikonex/fraud-risk/internal/domain/fraudcase"
	domainrisksignal "zoikonex/fraud-risk/internal/domain/risksignal"
)

const (
	tenant     = "10000000-0000-0000-0000-000000000001"
	subscriber = "30000000-0000-0000-0000-000000000001"
	account    = "40000000-0000-0000-0000-000000000001"
)

func scorer(score int) *fakeScorer {
	return &fakeScorer{resp: &domainrisksignal.AIScoreResponse{
		Score: score, Confidence: 0.9, ModelID: "m1", ModelVersion: "1", Explanation: "test",
	}}
}

func openCase(id, status, subscriberID, accountID string, detected time.Time) *domainfraudcase.FraudCase {
	return &domainfraudcase.FraudCase{
		ID: id, TenantID: tenant, Status: status, SubscriberID: subscriberID, AccountID: accountID,
		CaseType: "SIM_SWAP", Version: 1, DetectedAt: detected,
	}
}

// A signal about a subscriber with an open case is linked to that case, and
// a high score triages the case (OPEN -> INVESTIGATING -> ESCALATED).
func TestScoreAndIngestLinksSignalToOpenCase(t *testing.T) {
	cases := newFakeCaseRepo()
	now := time.Now()
	_ = cases.Create(context.Background(), openCase("case-closed", domainfraudcase.StatusClosed, subscriber, "", now))
	_ = cases.Create(context.Background(), openCase("case-account", domainfraudcase.StatusOpen, "", account, now))
	_ = cases.Create(context.Background(), openCase("case-sub", domainfraudcase.StatusOpen, subscriber, "", now.Add(-time.Hour)))
	outbox := &fakeOutboxRepo{}
	uc := NewRiskSignalUsecase(&fakeSignalRepo{}, cases, outbox, &fakeTxManager{}, scorer(95), 80)

	sig, err := uc.ScoreAndIngest(context.Background(), tenant, "cor-1", "usage.record.v1",
		`{"subscriber_id":"`+subscriber+`","account_id":"`+account+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if sig.FraudCaseID != "case-sub" {
		t.Fatalf("linked to %q, want case-sub (subscriber match wins over account)", sig.FraudCaseID)
	}
	fc, _ := cases.GetByID(context.Background(), tenant, "case-sub")
	if fc.Status != domainfraudcase.StatusEscalated {
		t.Errorf("case status %s, want ESCALATED", fc.Status)
	}
	// investigate event + escalate event + signal event
	if len(outbox.messages) != 3 {
		t.Errorf("outbox messages = %d, want 3", len(outbox.messages))
	}
}

func TestScoreAndIngestLeavesSignalUnlinkedWithoutOpenCase(t *testing.T) {
	cases := newFakeCaseRepo()
	_ = cases.Create(context.Background(), openCase("case-closed", domainfraudcase.StatusClosed, subscriber, "", time.Now()))
	for name, payload := range map[string]string{
		"only a closed case":  `{"subscriber_id":"` + subscriber + `"}`,
		"no subject in event": `{"amount":5}`,
		"subject is not uuid": `{"subscriber_id":"sub-1"}`,
		"payload is not json": `not json`,
	} {
		t.Run(name, func(t *testing.T) {
			uc := NewRiskSignalUsecase(&fakeSignalRepo{}, cases, &fakeOutboxRepo{}, &fakeTxManager{}, scorer(95), 80)
			sig, err := uc.ScoreAndIngest(context.Background(), tenant, "cor-1", "usage.record.v1", payload)
			if err != nil {
				t.Fatal(err)
			}
			if sig.FraudCaseID != "" {
				t.Fatalf("linked to %q, want unlinked", sig.FraudCaseID)
			}
		})
	}
	if cases.updateCalls != 0 {
		t.Errorf("no case should be updated, got %d updates", cases.updateCalls)
	}
}

// A low score links the signal but does not move the case.
func TestScoreAndIngestBelowThresholdDoesNotTriage(t *testing.T) {
	cases := newFakeCaseRepo()
	_ = cases.Create(context.Background(), openCase("case-sub", domainfraudcase.StatusOpen, subscriber, "", time.Now()))
	uc := NewRiskSignalUsecase(&fakeSignalRepo{}, cases, &fakeOutboxRepo{}, &fakeTxManager{}, scorer(40), 80)
	sig, err := uc.ScoreAndIngest(context.Background(), tenant, "cor-1", "usage.record.v1", `{"subscriber_id":"`+subscriber+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if sig.FraudCaseID != "case-sub" {
		t.Fatalf("linked to %q, want case-sub", sig.FraudCaseID)
	}
	if fc, _ := cases.GetByID(context.Background(), tenant, "case-sub"); fc.Status != domainfraudcase.StatusOpen {
		t.Errorf("case status %s, want OPEN", fc.Status)
	}
}

// Two signals about the same subscriber can move the case at the same time.
// The loser of the version check rolls back and runs again against the fresh
// case; exactly one signal is stored and the case is moved.
func TestScoreAndIngestRetriesAfterVersionConflict(t *testing.T) {
	cases := newFakeCaseRepo()
	_ = cases.Create(context.Background(), openCase("case-sub", domainfraudcase.StatusOpen, subscriber, "", time.Now()))
	cases.conflicts = 1
	signals := &fakeSignalRepo{}
	outbox := &fakeOutboxRepo{}
	uc := NewRiskSignalUsecase(signals, cases, outbox, &fakeTxManager{signals: signals, outbox: outbox}, scorer(85), 80)

	sig, err := uc.ScoreAndIngest(context.Background(), tenant, "cor-1", "usage.record.v1", `{"subscriber_id":"`+subscriber+`"}`)
	if err != nil || sig == nil {
		t.Fatalf("ingest: %v, %v", sig, err)
	}
	if len(signals.signals) != 1 {
		t.Fatalf("signals stored = %d, want 1", len(signals.signals))
	}
	fc, _ := cases.GetByID(context.Background(), tenant, "case-sub")
	if fc.Status != domainfraudcase.StatusInvestigating {
		t.Errorf("case status %s, want INVESTIGATING after the retry", fc.Status)
	}
}

// When triage keeps failing, nothing is committed and the ingest fails, so the
// caller (a Kafka consumer redelivers) tries again later. A signal is never
// stored with its case silently left unmoved.
func TestScoreAndIngestFailsWholeWhenTriageKeepsFailing(t *testing.T) {
	cases := newFakeCaseRepo()
	_ = cases.Create(context.Background(), openCase("case-sub", domainfraudcase.StatusOpen, subscriber, "", time.Now()))
	cases.conflicts = 100
	signals := &fakeSignalRepo{}
	outbox := &fakeOutboxRepo{}
	uc := NewRiskSignalUsecase(signals, cases, outbox, &fakeTxManager{signals: signals, outbox: outbox}, scorer(95), 80)

	sig, err := uc.ScoreAndIngest(context.Background(), tenant, "cor-1", "usage.record.v1", `{"subscriber_id":"`+subscriber+`"}`)
	if err == nil || sig != nil {
		t.Fatalf("ingest must fail when triage cannot be applied: %+v, %v", sig, err)
	}
	if len(signals.signals) != 0 || len(outbox.messages) != 0 {
		t.Fatalf("nothing may be committed: signals=%d outbox=%d", len(signals.signals), len(outbox.messages))
	}
	if cases.updateCalls != ingestAttempts {
		t.Errorf("attempts = %d, want %d", cases.updateCalls, ingestAttempts)
	}
	fc, _ := cases.GetByID(context.Background(), tenant, "case-sub")
	if fc.Status != domainfraudcase.StatusOpen {
		t.Errorf("case status %s, want OPEN", fc.Status)
	}
}
