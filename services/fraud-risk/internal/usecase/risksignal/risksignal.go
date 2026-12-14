package risksignal

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
	"zoikonex/fraud-risk/internal/domain/risksignal"
	"zoikonex/fraud-risk/internal/repository/postgres"
)

type RiskSignalUsecase interface {
	IngestSignal(ctx context.Context, tenantID, caseID, source, signalType string, score int, rawSignal string, modelID, modelVersion string, modelConfidence float64, modelExplanation string) (*risksignal.RiskSignal, error)
	ScoreAndIngest(ctx context.Context, tenantID, correlationID, eventType, rawPayload string) (*risksignal.RiskSignal, error)
	ListByCaseID(ctx context.Context, caseID string, limit int) ([]risksignal.RiskSignal, error)
	ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]risksignal.RiskSignal, string, error)
	AggregateScoreForCase(ctx context.Context, caseID string) (int, string, error)
}

type riskSignalUsecase struct {
	signalRepo     risksignal.RiskSignalRepository
	caseRepo       fraudcase.FraudCaseRepository
	outboxRepo     fraudcase.OutboxRepository
	txManager      postgres.TxManager
	scorer         risksignal.AIScorer
	scoreThreshold int
}

func NewRiskSignalUsecase(
	signalRepo risksignal.RiskSignalRepository,
	caseRepo fraudcase.FraudCaseRepository,
	outboxRepo fraudcase.OutboxRepository,
	txManager postgres.TxManager,
	scorer risksignal.AIScorer,
	scoreThreshold int,
) RiskSignalUsecase {
	return &riskSignalUsecase{
		signalRepo:     signalRepo,
		caseRepo:       caseRepo,
		outboxRepo:     outboxRepo,
		txManager:      txManager,
		scorer:         scorer,
		scoreThreshold: scoreThreshold,
	}
}

func (u *riskSignalUsecase) ScoreAndIngest(ctx context.Context, tenantID, correlationID, eventType, rawPayload string) (*risksignal.RiskSignal, error) {
	// 1. Call AI Scorer. The wire payload is the raw JSON string from the HTTP
	// call / Kafka message; the scorer wants a structured map for feature
	// extraction, so decode it (falling back to a single-field wrapper when the
	// payload is not a JSON object — e.g. a bare string or malformed body).
	rawMap := map[string]any{}
	if err := json.Unmarshal([]byte(rawPayload), &rawMap); err != nil {
		rawMap = map[string]any{"raw": rawPayload}
	}
	scoreReq := risksignal.AIScoreRequest{
		TenantID:      tenantID,
		CorrelationID: correlationID,
		EventType:     eventType,
		RawPayload:    rawMap,
	}

	scoreResp, scoreErr := u.scorer.Score(ctx, scoreReq)
	if scoreErr == nil && scoreResp == nil {
		scoreErr = errors.New("scorer returned no response")
	}
	// A failed or missing scorer must not produce a score: score 0 reads as
	// "low risk" and a MANUAL source would claim an analyst looked at it.
	// The event is kept as an UNSCORED signal with the reason.
	aiScoringFailed := scoreErr != nil

	var created *risksignal.RiskSignal

	// 2. Transact: Create Signal + Auto-Escalate Case
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		// Link the signal to the case already open about the same subscriber,
		// account or customer named in the event. With no such case the
		// signal stays unlinked; analysts open cases, signals do not.
		caseID, err := u.caseRepo.FindOpenCaseForSubject(ctx, tenantID, subjectFromPayload(rawMap))
		if err != nil {
			return err
		}

		var signal *risksignal.RiskSignal
		if aiScoringFailed {
			signal, err = risksignal.NewUnscoredRiskSignal("", tenantID, caseID, eventType, rawPayload, "AI scoring failed: "+scoreErr.Error())
		} else {
			signal, err = risksignal.NewAIRiskSignal("", tenantID, caseID, eventType, scoreResp.Score, rawPayload,
				scoreResp.ModelID, scoreResp.ModelVersion, scoreResp.Confidence, scoreResp.Explanation)
		}
		if err != nil {
			return err
		}

		if err := u.signalRepo.Create(ctx, signal); err != nil {
			return err
		}

		// Publish signal event
		event := map[string]any{
			"signal_id":      signal.ID,
			"tenant_id":      signal.TenantID,
			"signal_source":  signal.SignalSource,
			"fraud_case_id":  signal.FraudCaseID,
			"scoring_status": risksignal.ScoringStatusScored,
		}
		if aiScoringFailed {
			event["scoring_status"] = risksignal.ScoringStatusUnscored
			event["signal_score"] = nil
			event["scoring_failure_reason"] = signal.ScoringFailureReason
		} else {
			event["signal_score"] = signal.SignalScore
			event["model_explanation"] = scoreResp.Explanation
		}
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &fraudcase.Outbox{
			AggregateType: "RiskSignal",
			AggregateID:   signal.ID,
			EventType:     "SignalIngested",
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		if err := u.outboxRepo.Create(ctx, outboxMsg); err != nil {
			return err
		}

		created = signal
		return nil
	})
	if err != nil {
		return nil, err
	}

	// 3. Auto-triage of the linked case, after the signal is committed. A high
	// score moves an OPEN case to INVESTIGATING, and a very high one escalates
	// it. Each attempt updates the case and writes its events in one
	// transaction, so they never drift apart. A failure here must not lose the
	// signal: it is already stored and linked, and the analyst sees it on the
	// case. A version conflict means another signal moved the case at the same
	// time, so re-read it and decide again.
	if created.FraudCaseID != "" && created.IsScored() && created.SignalScore >= u.scoreThreshold {
		if terr := u.autoTriage(ctx, tenantID, created.FraudCaseID, created.SignalScore, scoreResp.Explanation); terr != nil {
			slog.Default().Error("fraud-risk: auto-triage failed; signal kept, case not moved",
				slog.String("tenant_id", tenantID), slog.String("fraud_case_id", created.FraudCaseID),
				slog.String("signal_id", created.ID), slog.String("error", terr.Error()))
		}
	}

	return created, nil
}

// autoTriageAttempts bounds the retries when parallel signals move the same case.
const autoTriageAttempts = 3

func (u *riskSignalUsecase) autoTriage(ctx context.Context, tenantID, caseID string, score int, explanation string) error {
	var err error
	for attempt := 0; attempt < autoTriageAttempts; attempt++ {
		err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
			fc, err := u.caseRepo.GetByID(ctx, tenantID, caseID)
			if err != nil || fc == nil {
				return err
			}
			if fc.Status == fraudcase.StatusOpen {
				event, err := fc.Investigate("ai-auto-triage", "system")
				if err != nil {
					return err
				}
				if err := u.caseRepo.Update(ctx, fc); err != nil {
					return err
				}
				if err := u.publishOutbox(ctx, "FraudCase", fc.ID, event.EventType, event); err != nil {
					return err
				}
			}
			if score >= 90 && (fc.Status == fraudcase.StatusOpen || fc.Status == fraudcase.StatusInvestigating) {
				event, err := fc.Escalate(explanation, "system")
				if err != nil {
					return err
				}
				if err := u.caseRepo.Update(ctx, fc); err != nil {
					return err
				}
				if err := u.publishOutbox(ctx, "FraudCase", fc.ID, event.EventType, event); err != nil {
					return err
				}
			}
			return nil
		})
		if !errors.Is(err, postgres.ErrConcurrencyConflict) {
			return err
		}
	}
	return err
}

func (u *riskSignalUsecase) publishOutbox(ctx context.Context, aggType, aggID, evtType string, payload any) error {
	p, _ := json.Marshal(payload)
	return u.outboxRepo.Create(ctx, &fraudcase.Outbox{
		AggregateType: aggType,
		AggregateID:   aggID,
		EventType:     evtType,
		PayloadJSON:   string(p),
		Status:        "PENDING",
	})
}

func (u *riskSignalUsecase) IngestSignal(ctx context.Context, tenantID, caseID, source, signalType string, score int, rawSignal string, modelID, modelVersion string, modelConfidence float64, modelExplanation string) (*risksignal.RiskSignal, error) {
	var created *risksignal.RiskSignal

	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		var signal *risksignal.RiskSignal
		var err error
		if source == risksignal.SourceAIModel {
			// AI-sourced signals must carry their model metadata before
			// validation runs (the AI guardrail check), so they cannot go
			// through NewRiskSignal, which validates immediately on construction.
			signal, err = risksignal.NewAIRiskSignal("", tenantID, caseID, signalType, score, rawSignal,
				modelID, modelVersion, modelConfidence, modelExplanation)
		} else {
			signal, err = risksignal.NewRiskSignal("", tenantID, caseID, source, signalType, score, rawSignal)
		}
		if err != nil {
			return err
		}

		if err := u.signalRepo.Create(ctx, signal); err != nil {
			return err
		}

		// Publish signal ingestion event through outbox
		payload, err := json.Marshal(map[string]any{
			"signal_id":     signal.ID,
			"tenant_id":     signal.TenantID,
			"fraud_case_id": signal.FraudCaseID,
			"signal_source": signal.SignalSource,
			"signal_type":   signal.SignalType,
			"signal_score":  signal.SignalScore,
			"model_id":      signal.ModelID,
			"detected_at":   signal.DetectedAt,
		})
		if err != nil {
			return err
		}

		outboxMsg := &fraudcase.Outbox{
			AggregateType: "RiskSignal",
			AggregateID:   signal.ID,
			EventType:     "SignalIngested",
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		if err := u.outboxRepo.Create(ctx, outboxMsg); err != nil {
			return err
		}

		created = signal
		return nil
	})

	return created, err
}

func (u *riskSignalUsecase) ListByCaseID(ctx context.Context, caseID string, limit int) ([]risksignal.RiskSignal, error) {
	return u.signalRepo.ListByCaseID(ctx, caseID, limit)
}

func (u *riskSignalUsecase) ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]risksignal.RiskSignal, string, error) {
	return u.signalRepo.ListByTenant(ctx, tenantID, limit, cursor)
}

func (u *riskSignalUsecase) AggregateScoreForCase(ctx context.Context, caseID string) (int, string, error) {
	signals, err := u.signalRepo.ListByCaseID(ctx, caseID, 200)
	if err != nil {
		return 0, "", err
	}

	// Convert domain signals
	var domainSignals []risksignal.RiskSignal
	for _, s := range signals {
		domainSignals = append(domainSignals, s)
	}

	score := risksignal.AggregateScore(domainSignals)
	level := fraudcase.CalculateRiskLevel(score)

	return score, level, nil
}

// subjectFromPayload reads who an event is about from its payload. Only
// well-formed UUIDs are used, because that is what cases store.
func subjectFromPayload(payload map[string]any) fraudcase.CaseSubject {
	str := func(key string) string {
		v, _ := payload[key].(string)
		v = strings.TrimSpace(v)
		if _, err := uuid.Parse(v); err != nil {
			return ""
		}
		return v
	}
	return fraudcase.CaseSubject{
		SubscriberID: str("subscriber_id"),
		AccountID:    str("account_id"),
		CustomerID:   str("customer_id"),
	}
}
