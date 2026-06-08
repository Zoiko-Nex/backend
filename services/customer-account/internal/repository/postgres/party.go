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

type partyRepository struct {
	pool *pgxpool.Pool
}

func NewPartyRepository(pool *pgxpool.Pool) party.PartyRepository {
	return &partyRepository{pool: pool}
}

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

	query := `
		INSERT INTO customer.parties
			(party_id, tenant_id, brand_id, party_type, first_name, middle_name, last_name,
			 legal_name, date_of_birth, status, trace_id, correlation_id, evidence_id, created_at, updated_at)
		VALUES
			(COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4,
			 $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		RETURNING party_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		p.PartyID, p.TenantID, p.BrandID, p.PartyType,
		p.FirstName, p.MiddleName, p.LastName, p.LegalName, p.DateOfBirth,
		p.Status, p.TraceID, p.CorrelationID, p.EvidenceID, p.CreatedAt, p.UpdatedAt,
	).Scan(&p.PartyID, &p.CreatedAt, &p.UpdatedAt)

	if err != nil {
		return fmt.Errorf("party create: %w", err)
	}
	return nil
}

func (r *partyRepository) GetByID(ctx context.Context, tenantID, partyID string) (*party.Party, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT party_id, tenant_id, brand_id, party_type, first_name, middle_name, last_name,
		       legal_name, date_of_birth, status, trace_id, correlation_id, evidence_id, created_at, updated_at
		FROM customer.parties
		WHERE party_id = $1::uuid AND tenant_id = $2::uuid
	`
	var p party.Party
	err := db.QueryRow(ctx, query, partyID, tenantID).Scan(
		&p.PartyID, &p.TenantID, &p.BrandID, &p.PartyType,
		&p.FirstName, &p.MiddleName, &p.LastName, &p.LegalName, &p.DateOfBirth,
		&p.Status, &p.TraceID, &p.CorrelationID, &p.EvidenceID, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("party get: %w", err)
	}
	return &p, nil
}

func (r *partyRepository) Update(ctx context.Context, p *party.Party) error {
	db := GetQueryer(ctx, r.pool)
	p.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE customer.parties
		SET first_name=$1, middle_name=$2, last_name=$3, legal_name=$4,
		    status=$5, updated_at=$6
		WHERE party_id=$7::uuid AND tenant_id=$8::uuid
	`
	cmd, err := db.Exec(ctx, query,
		p.FirstName, p.MiddleName, p.LastName, p.LegalName,
		p.Status, p.UpdatedAt, p.PartyID, p.TenantID,
	)
	if err != nil {
		return fmt.Errorf("party update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return errors.New("party not found or tenant mismatch")
	}
	return nil
}
