package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/domain/carrierusage"
)

type carrierUsageRepository struct{ pool *pgxpool.Pool }

func NewCarrierUsageRepository(pool *pgxpool.Pool) carrierusage.Repository {
	return &carrierUsageRepository{pool: pool}
}

func (r *carrierUsageRepository) Create(ctx context.Context, s *carrierusage.Snapshot) error {
	buckets, err := json.Marshal(s.Buckets)
	if err != nil {
		return err
	}
	db := GetQueryer(ctx, r.pool)
	err = db.QueryRow(ctx, `INSERT INTO usage.carrier_usage_snapshots
		(tenant_id, brand_id, msisdn, iccid_last4, provider, contract_version, provider_invocation_id,
		 read_at, buckets, created_by, updated_by, source_system)
		VALUES ($1::uuid, NULLIF($2,'')::uuid, $3, $4, $5, NULLIF($6,''), NULLIF($7,'')::uuid,
		        $8, $9::jsonb, NULLIF($10,''), NULLIF($10,''), 'integration-ecosystem')
		RETURNING snapshot_id, created_at`,
		s.TenantID, s.BrandID, s.MSISDN, s.ICCIDLast4, s.Provider, s.ContractVersion, s.InvocationID,
		s.ReadAt, string(buckets), s.CreatedBy).Scan(&s.SnapshotID, &s.CreatedAt)
	if err != nil {
		return fmt.Errorf("carrier usage snapshot create: %w", err)
	}
	return nil
}

func (r *carrierUsageRepository) Latest(ctx context.Context, tenantID, msisdn string) (*carrierusage.Snapshot, error) {
	db := GetQueryer(ctx, r.pool)
	var s carrierusage.Snapshot
	var buckets []byte
	err := db.QueryRow(ctx, `SELECT snapshot_id::text, tenant_id::text, COALESCE(brand_id::text,''), msisdn, iccid_last4,
		       provider, COALESCE(contract_version,''), COALESCE(provider_invocation_id::text,''), read_at, buckets,
		       created_at, COALESCE(created_by,'')
		FROM usage.carrier_usage_snapshots
		WHERE tenant_id = $1::uuid AND msisdn = $2 AND deleted_at IS NULL
		ORDER BY read_at DESC, created_at DESC
		LIMIT 1`, tenantID, msisdn).Scan(&s.SnapshotID, &s.TenantID, &s.BrandID, &s.MSISDN, &s.ICCIDLast4,
		&s.Provider, &s.ContractVersion, &s.InvocationID, &s.ReadAt, &buckets, &s.CreatedAt, &s.CreatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("carrier usage latest: %w", err)
	}
	if err := json.Unmarshal(buckets, &s.Buckets); err != nil {
		return nil, fmt.Errorf("carrier usage buckets: %w", err)
	}
	return &s, nil
}
