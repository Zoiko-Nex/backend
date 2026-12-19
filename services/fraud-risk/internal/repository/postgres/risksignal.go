package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/fraud-risk/internal/domain/risksignal"
)

type riskSignalRepository struct {
	pool *pgxpool.Pool
}

func NewRiskSignalRepository(pool *pgxpool.Pool) risksignal.RiskSignalRepository {
	return &riskSignalRepository{pool: pool}
}

func (r *riskSignalRepository) Create(ctx context.Context, signal *risksignal.RiskSignal) error {
	db := GetQueryer(ctx, r.pool)

	if signal.DetectedAt.IsZero() {
		signal.DetectedAt = time.Now().UTC()
	}
	if signal.DataResidencyRegion == "" {
		signal.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO fraud.risk_signals (
			signal_id, fraud_case_id, tenant_id, data_residency_region,
			signal_source, signal_type, signal_score,
			model_id, model_version, model_confidence, model_explanation,
			raw_signal, correlation_id, evidence_id, detected_at,
			scoring_status, scoring_failure_reason
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			NULLIF($2, '')::uuid, $3::uuid, $4,
			$5, $6, $7,
			$8, $9, $10, $11,
			$12::jsonb, $13, $14, $15,
			$16, NULLIF($17, '')
		)
		RETURNING signal_id, detected_at
	`

	status := signal.ScoringStatus
	if status == "" {
		status = risksignal.ScoringStatusScored
	}
	var score *int
	if signal.IsScored() {
		score = &signal.SignalScore
	}

	err := db.QueryRow(ctx, query,
		signal.ID,                   // $1
		signal.FraudCaseID,          // $2
		signal.TenantID,             // $3
		signal.DataResidencyRegion,  // $4
		signal.SignalSource,         // $5
		signal.SignalType,           // $6
		score,                       // $7 (NULL when unscored)
		signal.ModelID,              // $8
		signal.ModelVersion,         // $9
		signal.ModelConfidence,      // $10
		signal.ModelExplanation,     // $11
		signal.RawSignal,            // $12
		signal.CorrelationID,        // $13
		signal.EvidenceID,           // $14
		signal.DetectedAt,           // $15
		status,                      // $16
		signal.ScoringFailureReason, // $17
	).Scan(&signal.ID, &signal.DetectedAt)

	if err != nil {
		return fmt.Errorf("failed to create risk signal: %w", err)
	}

	return nil
}

func (r *riskSignalRepository) ListByCaseID(ctx context.Context, caseID string, limit int) ([]risksignal.RiskSignal, error) {
	db := GetQueryer(ctx, r.pool)

	if limit <= 0 || limit > 200 {
		limit = 50
	}

	query := `
		SELECT signal_id, fraud_case_id, tenant_id, data_residency_region,
		       signal_source, signal_type, signal_score,
		       model_id, model_version, model_confidence, model_explanation,
		       raw_signal, correlation_id, evidence_id, detected_at,
		       scoring_status, scoring_failure_reason
		FROM fraud.risk_signals
		WHERE fraud_case_id = $1::uuid
		ORDER BY detected_at DESC
		LIMIT $2
	`

	rows, err := db.Query(ctx, query, caseID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to list risk signals by case: %w", err)
	}
	defer rows.Close()

	return scanSignalRows(rows)
}

func (r *riskSignalRepository) ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]risksignal.RiskSignal, string, error) {
	db := GetQueryer(ctx, r.pool)

	if limit <= 0 || limit > 200 {
		limit = 50
	}

	query := `
		SELECT signal_id, fraud_case_id, tenant_id, data_residency_region,
		       signal_source, signal_type, signal_score,
		       model_id, model_version, model_confidence, model_explanation,
		       raw_signal, correlation_id, evidence_id, detected_at,
		       scoring_status, scoring_failure_reason
		FROM fraud.risk_signals
		WHERE tenant_id = $1::uuid
	`
	args := []any{tenantID}
	argIdx := 2

	if cursor != "" {
		query += fmt.Sprintf(" AND signal_id > $%d::uuid", argIdx)
		args = append(args, cursor)
		argIdx++
	}

	query += fmt.Sprintf(" ORDER BY detected_at DESC LIMIT $%d", argIdx)
	args = append(args, limit+1)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("failed to list risk signals by tenant: %w", err)
	}
	defer rows.Close()

	signals, err := scanSignalRows(rows)
	if err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(signals) > limit {
		nextCursor = signals[limit-1].ID
		signals = signals[:limit]
	}

	return signals, nextCursor, nil
}

func (r *riskSignalRepository) CountByCaseID(ctx context.Context, caseID string) (int, error) {
	db := GetQueryer(ctx, r.pool)

	query := `SELECT COUNT(*) FROM fraud.risk_signals WHERE fraud_case_id = $1::uuid`

	var count int
	err := db.QueryRow(ctx, query, caseID).Scan(&count)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, fmt.Errorf("failed to count risk signals: %w", err)
	}
	return count, nil
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func scanSignalRows(rows pgx.Rows) ([]risksignal.RiskSignal, error) {
	var signals []risksignal.RiskSignal
	for rows.Next() {
		var s risksignal.RiskSignal
		var caseID, modelID, modelVersion, modelExplanation, correlationID, evidenceID *string
		var modelConfidence *float64
		var score *int
		var failureReason *string

		err := rows.Scan(
			&s.ID, &caseID, &s.TenantID, &s.DataResidencyRegion,
			&s.SignalSource, &s.SignalType, &score,
			&modelID, &modelVersion, &modelConfidence, &modelExplanation,
			&s.RawSignal, &correlationID, &evidenceID, &s.DetectedAt,
			&s.ScoringStatus, &failureReason,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan risk signal row: %w", err)
		}

		if score != nil {
			s.SignalScore = *score
		}
		s.ScoringFailureReason = derefString(failureReason)
		s.FraudCaseID = derefString(caseID)
		s.ModelID = derefString(modelID)
		s.ModelVersion = derefString(modelVersion)
		if modelConfidence != nil {
			s.ModelConfidence = *modelConfidence
		}
		s.ModelExplanation = derefString(modelExplanation)
		s.CorrelationID = derefString(correlationID)
		s.EvidenceID = derefString(evidenceID)

		signals = append(signals, s)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during signal row iteration: %w", err)
	}

	return signals, nil
}
