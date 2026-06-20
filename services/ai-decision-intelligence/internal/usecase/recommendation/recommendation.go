package recommendation

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/zoiko/zoikonex/services/ai-decision-intelligence/internal/domain/recommendation"
)

// TxManager defines the standard ZoikoNex transaction interface (P1-5).
type TxManager interface {
	WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

type CreateRecommendationInput struct {
	TenantID            string
	BrandID             string
	TargetAggregateType string
	TargetAggregateID   string
	RecommendedAction   string
	ConfidenceScore     float64
	ModelVersionID      string
	Explanation         string
	RiskCategory        string
	HumanApprovalRequired bool
	CorrelationID       string
	EvidenceID          string
}

type Usecase interface {
	Create(ctx context.Context, in CreateRecommendationInput) (*recommendation.Recommendation, error)
	Apply(ctx context.Context, tenantID, id, updatedBy string) error
	Reject(ctx context.Context, tenantID, id, updatedBy string) error
}

type usecase struct {
	repo       recommendation.Repository
	outboxRepo recommendation.OutboxRepository
	txm        TxManager
}

func NewUsecase(repo recommendation.Repository, outboxRepo recommendation.OutboxRepository, txm TxManager) Usecase {
	return &usecase{
		repo:       repo,
		outboxRepo: outboxRepo,
		txm:        txm,
	}
}

func (uc *usecase) Create(ctx context.Context, in CreateRecommendationInput) (*recommendation.Recommendation, error) {
	reco := &recommendation.Recommendation{
		ID:                  generateUUID(), // helper function
		TenantID:            in.TenantID,
		BrandID:             in.BrandID,
		TargetAggregateType: in.TargetAggregateType,
		TargetAggregateID:   in.TargetAggregateID,
		RecommendedAction:   in.RecommendedAction,
		Status:              "DRAFTED",
		Metadata: recommendation.AIMetadata{
			ModelVersionID:        in.ModelVersionID,
			ConfidenceScore:       in.ConfidenceScore,
			Explanation:           in.Explanation,
			RiskCategory:          in.RiskCategory,
			HumanApprovalRequired: in.HumanApprovalRequired,
			EvidenceID:            in.EvidenceID,
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	// Transactional Outbox Pattern (P0-4)
	err := uc.txm.WithinTransaction(ctx, func(txCtx context.Context) error {
		// 1. Persist recommendation
		if err := uc.repo.Create(txCtx, reco); err != nil {
			return fmt.Errorf("repo.Create: %w", err)
		}

		// 2. Prepare event payload
		payload, _ := json.Marshal(reco)
		
		// 3. Persist outbox entry
		outboxEntry := &recommendation.OutboxEntry{
			ID:            generateUUID(),
			AggregateType: "Recommendation",
			AggregateID:   reco.ID,
			EventType:     "ai.recommendation.created.v1",
			PayloadJSON:   payload,
			TenantID:      in.TenantID,
			BrandID:       in.BrandID,
			CorrelationID: in.CorrelationID,
			EvidenceID:    in.EvidenceID,
		}

		return uc.outboxRepo.Create(txCtx, outboxEntry)
	})

	if err != nil {
		return nil, err
	}

	return reco, nil
}

func (uc *usecase) Apply(ctx context.Context, tenantID, id, updatedBy string) error {
	return uc.repo.UpdateStatus(ctx, tenantID, id, "APPLIED", updatedBy)
}

func (uc *usecase) Reject(ctx context.Context, tenantID, id, updatedBy string) error {
	return uc.repo.UpdateStatus(ctx, tenantID, id, "REJECTED", updatedBy)
}

// Simple UUID generator for the usecase
func generateUUID() string {
	// In production, we'd use github.com/google/uuid
	return time.Now().Format("20060102150405") // Dummy for structure only
}
