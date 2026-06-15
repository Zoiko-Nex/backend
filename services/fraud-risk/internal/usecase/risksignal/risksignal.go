package risksignal

import (
	"context"
	"encoding/json"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
	"zoikonex/fraud-risk/internal/domain/risksignal"
	"zoikonex/fraud-risk/internal/repository/postgres"
)

// RiskSignalUsecase defines the application-level operations for risk signal management.
type RiskSignalUsecase interface {
	IngestSignal(ctx context.Context, tenantID, caseID, source, signalType string, score int, rawSignal string, modelID, modelVersion string, modelConfidence float64, modelExplanation string) (*risksignal.RiskSignal, error)
	ListByCaseID(ctx context.Context, caseID string, limit int) ([]risksignal.RiskSignal, error)
	ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]risksignal.RiskSignal, string, error)
	AggregateScoreForCase(ctx context.Context, caseID string) (int, string, error)
}

type riskSignalUsecase struct {
	signalRepo risksignal.RiskSignalRepository
	outboxRepo fraudcase.OutboxRepository
	txManager  postgres.TxManager
}

func NewRiskSignalUsecase(
	signalRepo risksignal.RiskSignalRepository,
	outboxRepo fraudcase.OutboxRepository,
	txManager postgres.TxManager,
) RiskSignalUsecase {
	return &riskSignalUsecase{
		signalRepo: signalRepo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *riskSignalUsecase) IngestSignal(ctx context.Context, tenantID, caseID, source, signalType string, score int, rawSignal string, modelID, modelVersion string, modelConfidence float64, modelExplanation string) (*risksignal.RiskSignal, error) {
	var created *risksignal.RiskSignal

	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		signal, err := risksignal.NewRiskSignal("", tenantID, caseID, source, signalType, score, rawSignal)
		if err != nil {
			return err
		}

		// Attach AI metadata if this is an AI-sourced signal
		if source == risksignal.SourceAIModel {
			signal.WithAIMetadata(modelID, modelVersion, modelConfidence, modelExplanation)
			// Re-validate after adding AI metadata
			if err := signal.Validate(); err != nil {
				return err
			}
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
