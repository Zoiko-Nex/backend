package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/customer-account/internal/domain/consent"
)

type consentRepository struct{ pool *pgxpool.Pool }

// NewConsentRepository stores consent records (migration 000018).
func NewConsentRepository(pool *pgxpool.Pool) consent.Repository {
	return &consentRepository{pool: pool}
}

func (r *consentRepository) Add(ctx context.Context, tenantID, brandID, customerID string, records []consent.Record) error {
	for _, x := range records {
		if _, err := GetQueryer(ctx, r.pool).Exec(ctx, `INSERT INTO customer.consent_records
			(consent_id, tenant_id, brand_id, customer_id, topic, action, document_version, document_url, document_effective_from, seller,
			 how, proof, evidence_id, correlation_id, recorded_by, recorded_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, NULLIF($9, '')::date, $10, $11, $12, $13, $14, $15, $16)`,
			x.ID, tenantID, brandID, customerID, x.Topic, x.Action, x.Version, x.URL, x.EffectiveFrom, x.Seller,
			x.How, x.Proof, x.EvidenceID, GetCorrelationID(ctx), x.RecordedBy, x.RecordedAt); err != nil {
			return fmt.Errorf("add consent: %w", err)
		}
	}
	return nil
}

func (r *consentRepository) List(ctx context.Context, tenantID, customerID string) ([]consent.Record, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT consent_id::text, topic, action, document_version, document_url,
		       COALESCE(document_effective_from::text, ''), seller, how, proof, evidence_id, recorded_by, recorded_at
		  FROM customer.consent_records WHERE tenant_id = $1::uuid AND customer_id = $2::uuid
		 ORDER BY recorded_at DESC, topic`, tenantID, customerID)
	if err != nil {
		return nil, fmt.Errorf("list consent: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[consent.Record])
}
