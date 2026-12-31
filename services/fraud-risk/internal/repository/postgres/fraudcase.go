package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
)

var ErrConcurrencyConflict = errors.New("concurrency conflict: entity version mismatch")

type fraudCaseRepository struct {
	pool *pgxpool.Pool
}

func NewFraudCaseRepository(pool *pgxpool.Pool) fraudcase.FraudCaseRepository {
	return &fraudCaseRepository{pool: pool}
}

func (r *fraudCaseRepository) Create(ctx context.Context, fc *fraudcase.FraudCase) error {
	db := GetQueryer(ctx, r.pool)

	if fc.CreatedAt.IsZero() {
		fc.CreatedAt = time.Now().UTC()
	}
	if fc.UpdatedAt.IsZero() {
		fc.UpdatedAt = time.Now().UTC()
	}
	if fc.DetectedAt.IsZero() {
		fc.DetectedAt = time.Now().UTC()
	}
	if fc.Status == "" {
		fc.Status = fraudcase.StatusOpen
	}
	if fc.Version == 0 {
		fc.Version = 1
	}
	if fc.DataResidencyRegion == "" {
		fc.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO fraud.cases (
			fraud_case_id, tenant_id, brand_id, country_code, jurisdiction_code,
			data_residency_region, customer_id, subscriber_id, account_id,
			case_type, status, risk_score, risk_level, priority,
			description, evidence_summary, recommended_action, assigned_to,
			correlation_id, causation_id, source_system, trace_id, evidence_id,
			version, detected_at, created_at, created_by, updated_at, updated_by,
			report_channel
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4, $5,
			$6, NULLIF($7, '')::uuid, NULLIF($8, '')::uuid, NULLIF($9, '')::uuid,
			$10, $11, $12, $13, $14,
			$15, $16::jsonb, $17, $18,
			$19, $20, $21, $22, $23,
			$24, $25, $26, $27, $28, $29,
			NULLIF($30, '')
		)
		RETURNING fraud_case_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		fc.ID,                             // $1
		fc.TenantID,                       // $2
		fc.BrandID,                        // $3
		fc.CountryCode,                    // $4
		fc.JurisdictionCode,               // $5
		fc.DataResidencyRegion,            // $6
		fc.CustomerID,                     // $7
		fc.SubscriberID,                   // $8
		fc.AccountID,                      // $9
		fc.CaseType,                       // $10
		fc.Status,                         // $11
		fc.RiskScore,                      // $12
		fc.RiskLevel,                      // $13
		fc.Priority,                       // $14
		fc.Description,                    // $15
		nullableJSONB(fc.EvidenceSummary), // $16
		fc.RecommendedAction,              // $17
		fc.AssignedTo,                     // $18
		fc.CorrelationID,                  // $19
		fc.CausationID,                    // $20
		fc.SourceSystem,                   // $21
		fc.TraceID,                        // $22
		fc.EvidenceID,                     // $23
		fc.Version,                        // $24
		fc.DetectedAt,                     // $25
		fc.CreatedAt,                      // $26
		fc.CreatedBy,                      // $27
		fc.UpdatedAt,                      // $28
		fc.UpdatedBy,                      // $29
		fc.ReportChannel,                  // $30
	).Scan(&fc.ID, &fc.CreatedAt, &fc.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create fraud case: %w", err)
	}

	return nil
}

func (r *fraudCaseRepository) GetByID(ctx context.Context, tenantID, id string) (*fraudcase.FraudCase, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT fraud_case_id, tenant_id, brand_id, country_code, jurisdiction_code,
		       data_residency_region, customer_id, subscriber_id, account_id,
		       case_type, status, risk_score, risk_level, priority,
		       description, evidence_summary, recommended_action, assigned_to,
		       resolution_notes, correlation_id, causation_id, source_system,
		       trace_id, evidence_id, version, detected_at, resolved_at,
		       created_at, created_by, updated_at, updated_by, deleted_at, deleted_by,
		       COALESCE(report_channel, ''), fraud_confirmed
		FROM fraud.cases
		WHERE fraud_case_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL
	`

	var fc fraudcase.FraudCase
	var customerID, subscriberID, accountID *string
	var evidenceSummary, recommendedAction, assignedTo, resolutionNotes *string
	var correlationID, causationID, sourceSystem, traceID, evidenceID *string
	var createdBy, updatedBy, deletedBy *string

	err := db.QueryRow(ctx, query, id, tenantID).Scan(
		&fc.ID, &fc.TenantID, &fc.BrandID, &fc.CountryCode, &fc.JurisdictionCode,
		&fc.DataResidencyRegion, &customerID, &subscriberID, &accountID,
		&fc.CaseType, &fc.Status, &fc.RiskScore, &fc.RiskLevel, &fc.Priority,
		&fc.Description, &evidenceSummary, &recommendedAction, &assignedTo,
		&resolutionNotes, &correlationID, &causationID, &sourceSystem,
		&traceID, &evidenceID, &fc.Version, &fc.DetectedAt, &fc.ResolvedAt,
		&fc.CreatedAt, &createdBy, &fc.UpdatedAt, &updatedBy, &fc.DeletedAt, &deletedBy,
		&fc.ReportChannel, &fc.FraudConfirmed,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get fraud case by ID: %w", err)
	}

	// Map nullable fields
	fc.CustomerID = derefString(customerID)
	fc.SubscriberID = derefString(subscriberID)
	fc.AccountID = derefString(accountID)
	fc.EvidenceSummary = derefString(evidenceSummary)
	fc.RecommendedAction = derefString(recommendedAction)
	fc.AssignedTo = derefString(assignedTo)
	fc.ResolutionNotes = derefString(resolutionNotes)
	fc.CorrelationID = derefString(correlationID)
	fc.CausationID = derefString(causationID)
	fc.SourceSystem = derefString(sourceSystem)
	fc.TraceID = derefString(traceID)
	fc.EvidenceID = derefString(evidenceID)
	fc.CreatedBy = derefString(createdBy)
	fc.UpdatedBy = derefString(updatedBy)
	fc.DeletedBy = derefString(deletedBy)

	return &fc, nil
}

func (r *fraudCaseRepository) Update(ctx context.Context, fc *fraudcase.FraudCase) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := fc.Version
	newVersion := currentVersion + 1
	updatedAt := time.Now().UTC()

	query := `
		UPDATE fraud.cases
		SET status = $1, risk_score = $2, risk_level = $3, priority = $4,
		    description = $5, evidence_summary = $6::jsonb, recommended_action = $7,
		    assigned_to = $8, resolution_notes = $9,
		    correlation_id = $10, causation_id = $11, trace_id = $12, evidence_id = $13,
		    version = $14, resolved_at = $15, updated_at = $16, updated_by = $17,
		    fraud_confirmed = $21
		WHERE fraud_case_id = $18::uuid AND tenant_id = $19::uuid AND version = $20
		      AND deleted_at IS NULL
	`

	cmd, err := db.Exec(ctx, query,
		fc.Status,                         // $1
		fc.RiskScore,                      // $2
		fc.RiskLevel,                      // $3
		fc.Priority,                       // $4
		fc.Description,                    // $5
		nullableJSONB(fc.EvidenceSummary), // $6
		fc.RecommendedAction,              // $7
		fc.AssignedTo,                     // $8
		fc.ResolutionNotes,                // $9
		fc.CorrelationID,                  // $10
		fc.CausationID,                    // $11
		fc.TraceID,                        // $12
		fc.EvidenceID,                     // $13
		newVersion,                        // $14
		fc.ResolvedAt,                     // $15
		updatedAt,                         // $16
		fc.UpdatedBy,                      // $17
		fc.ID,                             // $18
		fc.TenantID,                       // $19
		currentVersion,                    // $20
		fc.FraudConfirmed,                 // $21
	)
	if err != nil {
		return fmt.Errorf("failed to update fraud case: %w", err)
	}

	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	fc.Version = newVersion
	fc.UpdatedAt = updatedAt
	return nil
}

func (r *fraudCaseRepository) ListByTenant(ctx context.Context, tenantID, status, caseType, riskLevel string, limit int, cursor string) ([]fraudcase.FraudCase, string, error) {
	db := GetQueryer(ctx, r.pool)

	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `
		SELECT fraud_case_id, tenant_id, brand_id, case_type, status,
		       risk_score, risk_level, priority, customer_id, assigned_to,
		       description, detected_at, created_at, version, COALESCE(report_channel, '')
		FROM fraud.cases
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
	`
	args := []any{tenantID}
	argIdx := 2

	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", argIdx)
		args = append(args, status)
		argIdx++
	}
	if caseType != "" {
		query += fmt.Sprintf(" AND case_type = $%d", argIdx)
		args = append(args, caseType)
		argIdx++
	}
	if riskLevel != "" {
		query += fmt.Sprintf(" AND risk_level = $%d", argIdx)
		args = append(args, riskLevel)
		argIdx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND fraud_case_id > $%d::uuid", argIdx)
		args = append(args, cursor)
		argIdx++
	}

	query += fmt.Sprintf(" ORDER BY detected_at DESC LIMIT $%d", argIdx)
	args = append(args, limit+1) // fetch one extra for cursor

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("failed to list fraud cases: %w", err)
	}
	defer rows.Close()

	var cases []fraudcase.FraudCase
	for rows.Next() {
		var fc fraudcase.FraudCase
		var customerID, assignedTo *string
		err := rows.Scan(
			&fc.ID, &fc.TenantID, &fc.BrandID, &fc.CaseType, &fc.Status,
			&fc.RiskScore, &fc.RiskLevel, &fc.Priority, &customerID, &assignedTo,
			&fc.Description, &fc.DetectedAt, &fc.CreatedAt, &fc.Version, &fc.ReportChannel,
		)
		if err != nil {
			return nil, "", fmt.Errorf("failed to scan fraud case row: %w", err)
		}
		fc.CustomerID = derefString(customerID)
		fc.AssignedTo = derefString(assignedTo)
		cases = append(cases, fc)
	}

	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("error during fraud case row iteration: %w", err)
	}

	// Cursor-based pagination
	var nextCursor string
	if len(cases) > limit {
		nextCursor = cases[limit-1].ID
		cases = cases[:limit]
	}

	return cases, nextCursor, nil
}

func (r *fraudCaseRepository) ListByCustomer(ctx context.Context, tenantID, customerID string, limit int) ([]fraudcase.FraudCase, error) {
	db := GetQueryer(ctx, r.pool)

	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := `
		SELECT fraud_case_id, tenant_id, brand_id, case_type, status,
		       risk_score, risk_level, priority, customer_id,
		       description, detected_at, created_at, version
		FROM fraud.cases
		WHERE tenant_id = $1::uuid AND customer_id = $2::uuid AND deleted_at IS NULL
		ORDER BY detected_at DESC
		LIMIT $3
	`

	rows, err := db.Query(ctx, query, tenantID, customerID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to list fraud cases by customer: %w", err)
	}
	defer rows.Close()

	var cases []fraudcase.FraudCase
	for rows.Next() {
		var fc fraudcase.FraudCase
		var custID *string
		err := rows.Scan(
			&fc.ID, &fc.TenantID, &fc.BrandID, &fc.CaseType, &fc.Status,
			&fc.RiskScore, &fc.RiskLevel, &fc.Priority, &custID,
			&fc.Description, &fc.DetectedAt, &fc.CreatedAt, &fc.Version,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan fraud case row: %w", err)
		}
		fc.CustomerID = derefString(custID)
		cases = append(cases, fc)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during fraud case row iteration: %w", err)
	}

	return cases, nil
}

// SIMSwapMetrics reads the SIM_SWAP_FRAUD cases detected in [from, to) and
// summarises them for the FCC SIM-change record.
func (r *fraudCaseRepository) SIMSwapMetrics(ctx context.Context, tenantID string, from, to time.Time) (*fraudcase.SIMSwapMetrics, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT fraud_case_id::text, COALESCE(report_channel, ''), fraud_confirmed, detected_at, resolved_at, status
		FROM fraud.cases
		WHERE tenant_id = $1::uuid AND case_type = 'SIM_SWAP_FRAUD'
		  AND detected_at >= $2 AND detected_at < $3 AND deleted_at IS NULL
		ORDER BY detected_at`, tenantID, from, to)
	if err != nil {
		return nil, fmt.Errorf("sim swap metrics: %w", err)
	}
	defer rows.Close()
	m := &fraudcase.SIMSwapMetrics{CaseIDs: []string{}}
	var total time.Duration
	var resolved int64
	for rows.Next() {
		var id, channel, status string
		var confirmed *bool
		var detected time.Time
		var resolvedAt *time.Time
		if err := rows.Scan(&id, &channel, &confirmed, &detected, &resolvedAt, &status); err != nil {
			return nil, fmt.Errorf("sim swap metrics scan: %w", err)
		}
		m.CasesOpened++
		m.CaseIDs = append(m.CaseIDs, id)
		if channel == fraudcase.ReportChannelCustomer {
			m.Complaints++
		}
		switch {
		case confirmed == nil:
			m.Undecided++
		case *confirmed:
			m.ConfirmedFraudulent++
			if resolvedAt != nil {
				total += resolvedAt.Sub(detected)
				resolved++
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if resolved > 0 {
		mean := int64(total.Seconds()) / resolved
		m.MeanRemediationSeconds = &mean
	}
	return m, nil
}

func (r *fraudCaseRepository) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT status, COUNT(*) as cnt
		FROM fraud.cases
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL
		GROUP BY status
	`

	rows, err := db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to count fraud cases by status: %w", err)
	}
	defer rows.Close()

	counts := make(map[string]int)
	for rows.Next() {
		var status string
		var cnt int
		if err := rows.Scan(&status, &cnt); err != nil {
			return nil, fmt.Errorf("failed to scan count row: %w", err)
		}
		counts[status] = cnt
	}

	return counts, rows.Err()
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func nullableJSONB(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (r *fraudCaseRepository) FindOpenCaseForSubject(ctx context.Context, tenantID string, subject fraudcase.CaseSubject) (string, error) {
	if subject.Empty() {
		return "", nil
	}
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT fraud_case_id
		FROM fraud.cases
		WHERE tenant_id = $1::uuid
		  AND deleted_at IS NULL
		  AND status IN ('OPEN', 'INVESTIGATING', 'ESCALATED')
		  AND (subscriber_id = NULLIF($2, '')::uuid
		    OR account_id    = NULLIF($3, '')::uuid
		    OR customer_id   = NULLIF($4, '')::uuid)
		ORDER BY CASE
		           WHEN subscriber_id = NULLIF($2, '')::uuid THEN 0
		           WHEN account_id    = NULLIF($3, '')::uuid THEN 1
		           ELSE 2
		         END,
		         detected_at DESC
		LIMIT 1
	`
	var id string
	err := db.QueryRow(ctx, query, tenantID, subject.SubscriberID, subject.AccountID, subject.CustomerID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to find open fraud case: %w", err)
	}
	return id, nil
}
