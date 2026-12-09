package risksignal

import (
	"context"
	"errors"
	"strings"
	"testing"

	domainfraudcase "zoikonex/fraud-risk/internal/domain/fraudcase"
	domainrisksignal "zoikonex/fraud-risk/internal/domain/risksignal"
)

func TestRiskSignalUsecase_IngestSignal(t *testing.T) {
	t.Run("ingests a manual signal and writes outbox event", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{}
		caseRepo := newFakeCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, outboxRepo, &fakeTxManager{}, &fakeScorer{}, 80)

		signal, err := uc.IngestSignal(context.Background(), "tn_1", "case_1", domainrisksignal.SourceManual, "MANUAL_REVIEW", 40, `{"note":"x"}`, "", "", 0, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if signal.SignalScore != 40 {
			t.Errorf("expected score 40, got %d", signal.SignalScore)
		}
		if signalRepo.createCalls != 1 {
			t.Errorf("expected 1 signal persisted, got %d", signalRepo.createCalls)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "SignalIngested" {
			t.Errorf("expected SignalIngested outbox event")
		}
	})

	t.Run("rejects an out-of-range score and persists nothing", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{}
		caseRepo := newFakeCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, outboxRepo, &fakeTxManager{}, &fakeScorer{}, 80)

		_, err := uc.IngestSignal(context.Background(), "tn_1", "case_1", domainrisksignal.SourceManual, "MANUAL_REVIEW", 500, `{"note":"x"}`, "", "", 0, "")
		if !errors.Is(err, domainrisksignal.ErrInvalidSignalScore) {
			t.Fatalf("expected ErrInvalidSignalScore, got %v", err)
		}
		if signalRepo.createCalls != 0 {
			t.Errorf("expected no signal persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on validation failure")
		}
	})

	t.Run("AI_MODEL source with metadata ingests successfully", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{}
		caseRepo := newFakeCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, outboxRepo, &fakeTxManager{}, &fakeScorer{}, 80)

		signal, err := uc.IngestSignal(context.Background(), "tn_1", "case_1", domainrisksignal.SourceAIModel, "AI_ALERT", 60, `{"note":"x"}`, "model_1", "1.0.0", 0.9, "explanation")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if signal.ModelID != "model_1" || signal.ModelConfidence != 0.9 {
			t.Errorf("expected AI metadata to be persisted, got %+v", signal)
		}
		if signalRepo.createCalls != 1 {
			t.Errorf("expected 1 signal persisted, got %d", signalRepo.createCalls)
		}
		if len(outboxRepo.messages) != 1 {
			t.Errorf("expected 1 outbox event, got %d", len(outboxRepo.messages))
		}
	})

	t.Run("AI_MODEL source without metadata is rejected", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{}
		caseRepo := newFakeCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, outboxRepo, &fakeTxManager{}, &fakeScorer{}, 80)

		_, err := uc.IngestSignal(context.Background(), "tn_1", "case_1", domainrisksignal.SourceAIModel, "AI_ALERT", 60, `{"note":"x"}`, "", "", 0, "")
		if !errors.Is(err, domainrisksignal.ErrAIModelMissingMeta) {
			t.Fatalf("expected ErrAIModelMissingMeta, got %v", err)
		}
		if signalRepo.createCalls != 0 {
			t.Errorf("expected no signal persisted when AI metadata is missing")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event when AI metadata is missing")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{createErr: errors.New("db unavailable")}
		caseRepo := newFakeCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, outboxRepo, &fakeTxManager{}, &fakeScorer{}, 80)

		_, err := uc.IngestSignal(context.Background(), "tn_1", "case_1", domainrisksignal.SourceManual, "MANUAL_REVIEW", 40, `{"note":"x"}`, "", "", 0, "")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestRiskSignalUsecase_ScoreAndIngest(t *testing.T) {
	t.Run("scorer success ingests an AI-sourced signal with metadata attached", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{}
		caseRepo := newFakeCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		scorer := &fakeScorer{resp: &domainrisksignal.AIScoreResponse{
			Score:        75,
			Confidence:   0.9,
			Explanation:  "high velocity pattern",
			ModelID:      "fraud-scorer-v2",
			ModelVersion: "2.1.0",
			SignalType:   "PAYMENT_FRAUD_PATTERN",
		}}
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, outboxRepo, &fakeTxManager{}, scorer, 80)

		signal, err := uc.ScoreAndIngest(context.Background(), "tn_1", "cor_1", "PAYMENT_ANOMALY", `{"amount":500}`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if scorer.calls != 1 {
			t.Errorf("expected scorer to be called once, got %d", scorer.calls)
		}
		if signal.SignalSource != domainrisksignal.SourceAIModel {
			t.Errorf("expected source %s, got %s", domainrisksignal.SourceAIModel, signal.SignalSource)
		}
		if signal.SignalScore != 75 {
			t.Errorf("expected score 75, got %d", signal.SignalScore)
		}
		if signal.ModelID != "fraud-scorer-v2" || signal.ModelVersion != "2.1.0" || signal.ModelConfidence != 0.9 {
			t.Errorf("expected AI metadata to be persisted on the signal, got %+v", signal)
		}
		if signalRepo.createCalls != 1 {
			t.Errorf("expected 1 signal persisted, got %d", signalRepo.createCalls)
		}
		if len(outboxRepo.messages) != 1 {
			t.Errorf("expected 1 outbox message, got %d", len(outboxRepo.messages))
		}
	})

	t.Run("scorer failure is stored UNSCORED, not as a zero score or a manual decision", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{}
		caseRepo := newFakeCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		scorer := &fakeScorer{err: errors.New("ai provider unreachable")}
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, outboxRepo, &fakeTxManager{}, scorer, 80)

		signal, err := uc.ScoreAndIngest(context.Background(), "tn_1", "cor_1", "PAYMENT_ANOMALY", `{"amount":500}`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if signal.IsScored() {
			t.Fatalf("expected UNSCORED signal, got status %q", signal.ScoringStatus)
		}
		if signal.SignalSource == domainrisksignal.SourceManual {
			t.Errorf("unscored signal must not claim a MANUAL source")
		}
		if !strings.Contains(signal.ScoringFailureReason, "ai provider unreachable") {
			t.Errorf("failure reason = %q, want the scorer error", signal.ScoringFailureReason)
		}
		if signalRepo.createCalls != 1 {
			t.Errorf("expected the event kept as 1 signal, got %d", signalRepo.createCalls)
		}
		if len(outboxRepo.messages) != 1 || !strings.Contains(outboxRepo.messages[0].PayloadJSON, `"scoring_status":"UNSCORED"`) ||
			!strings.Contains(outboxRepo.messages[0].PayloadJSON, `"signal_score":null`) {
			t.Errorf("outbox event must say UNSCORED with a null score, got %+v", outboxRepo.messages)
		}
	})

	t.Run("unconfigured scorer is stored UNSCORED", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{}
		uc := NewRiskSignalUsecase(signalRepo, newFakeCaseRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, domainrisksignal.UnconfiguredScorer{}, 80)
		signal, err := uc.ScoreAndIngest(context.Background(), "tn_1", "cor_1", "SIM_SWAP", `{}`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if signal.IsScored() || !strings.Contains(signal.ScoringFailureReason, "no AI scorer configured") {
			t.Errorf("got status=%q reason=%q", signal.ScoringStatus, signal.ScoringFailureReason)
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{createErr: errors.New("db unavailable")}
		caseRepo := newFakeCaseRepo()
		outboxRepo := &fakeOutboxRepo{}
		scorer := &fakeScorer{resp: &domainrisksignal.AIScoreResponse{
			Score: 60, Confidence: 0.7, ModelID: "m1", ModelVersion: "v1",
		}}
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, outboxRepo, &fakeTxManager{}, scorer, 80)

		_, err := uc.ScoreAndIngest(context.Background(), "tn_1", "cor_1", "PAYMENT_ANOMALY", `{"amount":500}`)
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestRiskSignalUsecase_ListByCaseID(t *testing.T) {
	signalRepo := &fakeSignalRepo{signals: []domainrisksignal.RiskSignal{
		{FraudCaseID: "case_1", SignalScore: 10},
		{FraudCaseID: "case_2", SignalScore: 20},
	}}
	caseRepo := newFakeCaseRepo()
	uc := NewRiskSignalUsecase(signalRepo, caseRepo, &fakeOutboxRepo{}, &fakeTxManager{}, &fakeScorer{}, 80)

	got, err := uc.ListByCaseID(context.Background(), "case_1", 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 signal, got %d", len(got))
	}
}

func TestRiskSignalUsecase_ListByTenant(t *testing.T) {
	signalRepo := &fakeSignalRepo{signals: []domainrisksignal.RiskSignal{
		{TenantID: "tn_1", SignalScore: 10},
		{TenantID: "tn_2", SignalScore: 20},
	}}
	caseRepo := newFakeCaseRepo()
	uc := NewRiskSignalUsecase(signalRepo, caseRepo, &fakeOutboxRepo{}, &fakeTxManager{}, &fakeScorer{}, 80)

	got, _, err := uc.ListByTenant(context.Background(), "tn_1", 10, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 signal, got %d", len(got))
	}
}

func TestRiskSignalUsecase_AggregateScoreForCase(t *testing.T) {
	t.Run("aggregates signals into a score and risk level", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{signals: []domainrisksignal.RiskSignal{
			{FraudCaseID: "case_1", SignalScore: 20},
			{FraudCaseID: "case_1", SignalScore: 80},
		}}
		caseRepo := newFakeCaseRepo()
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, &fakeOutboxRepo{}, &fakeTxManager{}, &fakeScorer{}, 80)

		// Traced via AggregateScore: weights 0.5, 1.0; totalWeight=1.5
		// weightedSum = 20*0.5 + 80*1.0 = 90; avg = int(90/1.5) = 60
		// max = 80; blended = int(60*0.4 + 80*0.6) = 72 -> RiskLevelHigh (>=70)
		score, level, err := uc.AggregateScoreForCase(context.Background(), "case_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if score != 72 {
			t.Errorf("expected score 72, got %d", score)
		}
		if level != domainfraudcase.RiskLevelHigh {
			t.Errorf("expected risk level %s, got %s", domainfraudcase.RiskLevelHigh, level)
		}
	})

	t.Run("no signals returns zero score and CLEAR level", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{}
		caseRepo := newFakeCaseRepo()
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, &fakeOutboxRepo{}, &fakeTxManager{}, &fakeScorer{}, 80)

		score, level, err := uc.AggregateScoreForCase(context.Background(), "case_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if score != 0 {
			t.Errorf("expected score 0, got %d", score)
		}
		if level != domainfraudcase.RiskLevelClear {
			t.Errorf("expected risk level %s, got %s", domainfraudcase.RiskLevelClear, level)
		}
	})

	t.Run("repository failure propagates", func(t *testing.T) {
		signalRepo := &fakeSignalRepo{listErr: errors.New("db unavailable")}
		caseRepo := newFakeCaseRepo()
		uc := NewRiskSignalUsecase(signalRepo, caseRepo, &fakeOutboxRepo{}, &fakeTxManager{}, &fakeScorer{}, 80)

		_, _, err := uc.AggregateScoreForCase(context.Background(), "case_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
	})
}
