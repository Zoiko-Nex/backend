package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/customer-account/internal/domain/party"
)

// partyRepository persists the Party aggregate against the post-ADR-013 schema.
//
// PRIVACY (ZN-ADR-013): customer.parties holds NO raw PII columns — they were
// dropped in migration 000003. All name/DOB data lives in the identity-tenancy
// PII vault, referenced here only by pii_token. This repo never reads or writes
// first_name/last_name/legal_name/date_of_birth.
type partyRepository struct {
	pool *pgxpool.Pool
}

func NewPartyRepository(pool *pgxpool.Pool) party.PartyRepository {
	return &partyRepository{pool: pool}
}

// partyColumns is the canonical column list shared by SELECT statements.
// Nullable text columns are COALESCEd to ” so they scan into plain Go strings.
const partyColumns = `
	party_id, tenant_id, brand_id, pii_token::text, party_type, status,
	data_residency_region, COALESCE(jurisdiction_code,''), version, COALESCE(source_system,''),
	COALESCE(causation_id,''), COALESCE(created_by,''), COALESCE(updated_by,''), deleted_at, COALESCE(deleted_by,''),
	COALESCE(trace_id,''), COALESCE(correlation_id,''), COALESCE(evidence_id,''), created_at, updated_at, COALESCE(masked_name,'')`

func (r *partyRepository) Create(ctx context.Context, p *party.Party) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}
	if p.Status == "" {
		p.Status = party.StatusActive
	}
	if p.Version == 0 {
		p.Version = 1
	}

	query := `
		INSERT INTO customer.parties
			(party_id, tenant_id, brand_id, pii_token, party_type, status,
			 data_residency_region, jurisdiction_code, version, source_system,
			 causation_id, created_by, updated_by,
			 trace_id, correlation_id, evidence_id, created_at, updated_at, masked_name)
		VALUES
			(COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid,
			 $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
		RETURNING party_id, created_at, updated_at
	`
	err := db.QueryRow(ctx, query,
		p.PartyID, p.TenantID, p.BrandID, p.PIIToken, p.PartyType, p.Status,
		p.DataResidencyRegion, nullStr(p.JurisdictionCode), p.Version, nullStr(p.SourceSystem),
		nullStr(p.CausationID), nullStr(p.CreatedBy), nullStr(p.UpdatedBy),
		nullStr(p.TraceID), nullStr(p.CorrelationID), nullStr(p.EvidenceID), p.CreatedAt, p.UpdatedAt, nullStr(p.MaskedName),
	).Scan(&p.PartyID, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("party create: %w", err)
	}
	return nil
}

func (r *partyRepository) GetByID(ctx context.Context, tenantID, partyID string) (*party.Party, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + partyColumns + `
		FROM customer.parties
		WHERE party_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL`
	p, err := scanParty(db.QueryRow(ctx, query, partyID, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("party get: %w", err)
	}
	return p, nil
}

// Update persists a state change with optimistic locking (ZN-ADR-004).
// The domain mutators (UpdatePIIToken/Suspend/Reactivate/MarkErased) have already
// incremented p.Version, so the guard matches the prior version (p.Version-1).
func (r *partyRepository) Update(ctx context.Context, p *party.Party) error {
	db := GetQueryer(ctx, r.pool)
	p.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE customer.parties
		SET pii_token=$1::uuid, status=$2, version=$3, causation_id=$4,
		    updated_by=$5, updated_at=$6, masked_name=$10
		WHERE party_id=$7::uuid AND tenant_id=$8::uuid AND version=$9
	`
	cmd, err := db.Exec(ctx, query,
		p.PIIToken, p.Status, p.Version, nullStr(p.CausationID),
		nullStr(p.UpdatedBy), p.UpdatedAt, p.PartyID, p.TenantID, p.Version-1, nullStr(p.MaskedName),
	)
	if err != nil {
		return fmt.Errorf("party update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		// Either the row is gone/tenant mismatch, or another writer bumped the version.
		return party.ErrVersionConflict
	}
	return nil
}

func scanParty(row pgx.Row) (*party.Party, error) {
	var p party.Party
	err := row.Scan(
		&p.PartyID, &p.TenantID, &p.BrandID, &p.PIIToken, &p.PartyType, &p.Status,
		&p.DataResidencyRegion, &p.JurisdictionCode, &p.Version, &p.SourceSystem,
		&p.CausationID, &p.CreatedBy, &p.UpdatedBy, &p.DeletedAt, &p.DeletedBy,
		&p.TraceID, &p.CorrelationID, &p.EvidenceID, &p.CreatedAt, &p.UpdatedAt, &p.MaskedName,
	)
	if err != nil {
		return nil, err
	}
	return &p, nil
}
