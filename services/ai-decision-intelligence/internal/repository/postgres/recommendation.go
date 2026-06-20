package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/services/ai-decision-intelligence/internal/domain/recommendation"
)

// Store represents the isolated database foundation for Domain 16.
type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// WithinTransaction implements the TxManager interface (P1-5).
// It ensures that Domain 16 writes are atomic and follow ZN-ADR-004.
func (s *Store) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}

	// We wrap the transaction in the context for use by the repository implementation.
	txCtx := context.WithValue(ctx, "tx", tx)

	if err := fn(txCtx); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}

	return tx.Commit(ctx)
}

// RecommendationRepository implements Domain 16 storage logic.
type RecommendationRepository struct {
	store *Store
}

func NewRecommendationRepository(store *Store) *RecommendationRepository {
	return &RecommendationRepository{store: store}
}

func (r *RecommendationRepository) Create(ctx context.Context, reco *recommendation.Recommendation) error {
	q := `INSERT INTO ai.recommendations (
		id, tenant_id, brand_id, target_aggregate_type, target_aggregate_id,
		recommended_action, status, confidence_score, model_version_id,
		explanation, risk_category, human_approval_required, evidence_id
	) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`

	_, err := r.exec(ctx, q,
		reco.ID, reco.TenantID, reco.BrandID, reco.TargetAggregateType, reco.TargetAggregateID,
		reco.RecommendedAction, reco.Status, reco.Metadata.ConfidenceScore, reco.Metadata.ModelVersionID,
		reco.Metadata.Explanation, reco.Metadata.RiskCategory, reco.Metadata.HumanApprovalRequired, reco.Metadata.EvidenceID,
	)
	return err
}

func (r *RecommendationRepository) UpdateStatus(ctx context.Context, tenantID, id, status, updatedBy string) error {
	q := `UPDATE ai.recommendations SET status = $1, updated_at = NOW(), updated_by = $2 
	      WHERE id = $3 AND tenant_id = $4`
	_, err := r.exec(ctx, q, status, updatedBy, id, tenantID)
	return err
}

func (r *RecommendationRepository) GetByID(ctx context.Context, tenantID, id string) (*recommendation.Recommendation, error) {
	// Implementation would include row scanning here...
	return nil, nil 
}

func (r *RecommendationRepository) ListByTarget(ctx context.Context, tenantID, targetType, targetID string) ([]recommendation.Recommendation, error) {
	return nil, nil
}

// OutboxRepository implementation
type OutboxRepository struct {
	store *Store
}

func NewOutboxRepository(store *Store) *OutboxRepository {
	return &OutboxRepository{store: store}
}

func (r *OutboxRepository) Create(ctx context.Context, entry *recommendation.OutboxEntry) error {
	q := `INSERT INTO ai.outbox (
		aggregate_type, aggregate_id, event_type, payload_json, 
		tenant_id, brand_id, correlation_id, evidence_id
	) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`

	_, err := r.exec(ctx, q,
		entry.AggregateType, entry.AggregateID, entry.EventType, entry.PayloadJSON,
		entry.TenantID, entry.BrandID, entry.CorrelationID, entry.EvidenceID,
	)
	return err
}

// helper to handle both TX and non-TX calls
func (r *RecommendationRepository) exec(ctx context.Context, sql string, args ...any) (any, error) {
	if tx, ok := ctx.Value("tx").(pgx.Tx); ok {
		return tx.Exec(ctx, sql, args...)
	}
	return r.store.pool.Exec(ctx, sql, args...)
}

func (r *OutboxRepository) exec(ctx context.Context, sql string, args ...any) (any, error) {
	if tx, ok := ctx.Value("tx").(pgx.Tx); ok {
		return tx.Exec(ctx, sql, args...)
	}
	return r.store.pool.Exec(ctx, sql, args...)
}
