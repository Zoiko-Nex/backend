package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/payments/internal/domain/settlement"
)

type settlementRepository struct {
	pool *pgxpool.Pool
}

func NewSettlementRepository(pool *pgxpool.Pool) settlement.Repository {
	return &settlementRepository{pool: pool}
}

func (r *settlementRepository) Create(ctx context.Context, s *settlement.Settlement) error {
	db := GetQueryer(ctx, r.pool)
	if s.SettledAt.IsZero() {
		s.SettledAt = time.Now().UTC()
	}
	if s.DataResidencyRegion == "" {
		s.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO payments.settlement_records (
			settlement_id, payment_intent_id, tenant_id, data_residency_region,
			provider_name, settlement_batch_id, settlement_file_ref,
			gross_amount_minor_units, fee_amount_minor_units, net_amount_minor_units, currency_code,
			settled_at, evidence_id, correlation_id
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4,
			$5, NULLIF($6, ''), NULLIF($7, ''),
			$8, $9, $10, $11,
			$12, NULLIF($13, ''), NULLIF($14, '')
		)
		RETURNING settlement_id
	`
	err := db.QueryRow(ctx, query,
		s.ID, s.PaymentIntentID, s.TenantID, s.DataResidencyRegion,
		s.ProviderName, s.SettlementBatchID, s.SettlementFileRef,
		s.GrossAmountMinor, s.FeeAmountMinor, s.NetAmountMinor, s.CurrencyCode,
		s.SettledAt, s.EvidenceID, s.CorrelationID,
	).Scan(&s.ID)
	if err != nil {
		return fmt.Errorf("failed to create settlement record: %w", err)
	}
	return nil
}

func (r *settlementRepository) GetByID(ctx context.Context, tenantID, id string) (*settlement.Settlement, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectSettlementColumns + ` WHERE settlement_id = $1::uuid AND tenant_id = $2::uuid`
	s, err := scanSettlement(db.QueryRow(ctx, query, id, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return s, nil
}

func (r *settlementRepository) ListByIntent(ctx context.Context, tenantID, paymentIntentID string) ([]settlement.Settlement, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectSettlementColumns + ` WHERE tenant_id = $1::uuid AND payment_intent_id = $2::uuid ORDER BY settled_at DESC`
	rows, err := db.Query(ctx, query, tenantID, paymentIntentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []settlement.Settlement
	for rows.Next() {
		s, err := scanSettlement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

const selectSettlementColumns = `
	SELECT settlement_id, payment_intent_id, tenant_id, data_residency_region,
	       provider_name, settlement_batch_id, settlement_file_ref,
	       gross_amount_minor_units, fee_amount_minor_units, net_amount_minor_units, currency_code,
	       settled_at, evidence_id, correlation_id
	FROM payments.settlement_records`

func scanSettlement(row rowScanner) (*settlement.Settlement, error) {
	var s settlement.Settlement
	var batchID, fileRef, evidenceID, correlationID *string
	err := row.Scan(
		&s.ID, &s.PaymentIntentID, &s.TenantID, &s.DataResidencyRegion,
		&s.ProviderName, &batchID, &fileRef,
		&s.GrossAmountMinor, &s.FeeAmountMinor, &s.NetAmountMinor, &s.CurrencyCode,
		&s.SettledAt, &evidenceID, &correlationID,
	)
	if err != nil {
		return nil, err
	}
	s.SettlementBatchID = derefString(batchID)
	s.SettlementFileRef = derefString(fileRef)
	s.EvidenceID = derefString(evidenceID)
	s.CorrelationID = derefString(correlationID)
	return &s, nil
}
