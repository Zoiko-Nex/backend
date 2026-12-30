package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/identity-tenancy/internal/domain/piivault"
)

type piiVaultRepository struct{ pool *pgxpool.Pool }

// NewPIIVaultRepository stores the vault in schema pii_vault (migration 000020).
func NewPIIVaultRepository(pool *pgxpool.Pool) piivault.Repository {
	return &piiVaultRepository{pool: pool}
}

func (r *piiVaultRepository) LockSubject(ctx context.Context, tenantID, brandID, subjectID, actor string) (*piivault.Subject, error) {
	db := GetQueryer(ctx, r.pool)
	if _, err := db.Exec(ctx, `INSERT INTO pii_vault.subjects (tenant_id, brand_id, subject_id, created_by, updated_by, correlation_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $4, $5)
		ON CONFLICT (tenant_id, subject_id) DO NOTHING`,
		tenantID, brandID, subjectID, actor, GetCorrelationID(ctx)); err != nil {
		return nil, fmt.Errorf("create pii subject: %w", err)
	}
	var s piivault.Subject
	err := db.QueryRow(ctx, `SELECT id::text, tenant_id::text, brand_id::text, subject_id::text, COALESCE(wrapped_dek, ''), status, shredded_at
		FROM pii_vault.subjects WHERE tenant_id = $1::uuid AND subject_id = $2::uuid FOR UPDATE`, tenantID, subjectID).
		Scan(&s.ID, &s.TenantID, &s.BrandID, &s.SubjectID, &s.WrappedDEK, &s.Status, &s.ShreddedAt)
	if err != nil {
		return nil, fmt.Errorf("lock pii subject: %w", err)
	}
	return &s, nil
}

func (r *piiVaultRepository) SetWrappedDEK(ctx context.Context, s *piivault.Subject, actor string) error {
	return r.updateOne(ctx, "store data key", `UPDATE pii_vault.subjects
		SET wrapped_dek = $2, version = version + 1, updated_at = NOW(), updated_by = $3
		WHERE id = $1::uuid AND status = 'ACTIVE' AND wrapped_dek IS NULL`, s.ID, s.WrappedDEK, actor)
}

func (r *piiVaultRepository) Shred(ctx context.Context, s *piivault.Subject, reason, evidenceID, actor string) error {
	if _, err := GetQueryer(ctx, r.pool).Exec(ctx, `DELETE FROM pii_vault.search_index WHERE subject_ref = $1::uuid`, s.ID); err != nil {
		return fmt.Errorf("erase search index: %w", err)
	}
	return r.updateOne(ctx, "erase pii subject", `UPDATE pii_vault.subjects
		SET status = 'SHREDDED', wrapped_dek = NULL, shredded_at = NOW(), shredded_by = $3, shred_reason = $2,
		    evidence_id = NULLIF($4, ''), version = version + 1, updated_at = NOW(), updated_by = $3
		WHERE id = $1::uuid AND status = 'ACTIVE'`, s.ID, reason, actor, evidenceID)
}

func (r *piiVaultRepository) updateOne(ctx context.Context, what, query string, args ...any) error {
	tag, err := GetQueryer(ctx, r.pool).Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("%s: %d rows changed, want 1", what, tag.RowsAffected())
	}
	return nil
}

func (r *piiVaultRepository) Create(ctx context.Context, rec *piivault.Record, actor string) error {
	fields, err := json.Marshal(rec.Fields)
	if err != nil {
		return err
	}
	if _, err := GetQueryer(ctx, r.pool).Exec(ctx, `INSERT INTO pii_vault.records
		(pii_token, subject_ref, tenant_id, brand_id, fields, created_by, updated_by, correlation_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::jsonb, $6, $6, $7)`,
		rec.Token, rec.Subject.ID, rec.Subject.TenantID, rec.Subject.BrandID, string(fields), actor, GetCorrelationID(ctx)); err != nil {
		return fmt.Errorf("store pii record: %w", err)
	}
	return nil
}

func (r *piiVaultRepository) Index(ctx context.Context, rec *piivault.Record, terms []piivault.Term, digests []string) error {
	fields := make([]string, len(terms))
	for i, t := range terms {
		fields[i] = t.Field
	}
	if _, err := GetQueryer(ctx, r.pool).Exec(ctx, `INSERT INTO pii_vault.search_index (tenant_id, subject_ref, pii_token, field, digest)
		SELECT $1::uuid, $2::uuid, $3::uuid, t.field, t.digest FROM unnest($4::text[], $5::text[]) AS t(field, digest)`,
		rec.Subject.TenantID, rec.Subject.ID, rec.Token, fields, digests); err != nil {
		return fmt.Errorf("index pii record: %w", err)
	}
	return nil
}

func (r *piiVaultRepository) Find(ctx context.Context, tenantID, field string, digests []string, need int) ([]string, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT pii_token::text FROM pii_vault.search_index
		WHERE tenant_id = $1::uuid AND field = $2 AND digest = ANY($3::text[])
		GROUP BY pii_token HAVING count(*) >= $4 ORDER BY max(created_at) DESC LIMIT $5`,
		tenantID, field, digests, need, piivault.MaxMatches)
	if err != nil {
		return nil, fmt.Errorf("search pii index: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *piiVaultRepository) Get(ctx context.Context, tenantID, token string) (*piivault.Record, error) {
	var rec piivault.Record
	var fields []byte
	s := &rec.Subject
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT r.pii_token::text, r.fields, r.created_at,
		       s.id::text, s.tenant_id::text, s.brand_id::text, s.subject_id::text, COALESCE(s.wrapped_dek, ''), s.status, s.shredded_at
		  FROM pii_vault.records r JOIN pii_vault.subjects s ON s.id = r.subject_ref AND s.tenant_id = r.tenant_id
		 WHERE r.pii_token = $1::uuid AND r.tenant_id = $2::uuid`, token, tenantID).
		Scan(&rec.Token, &fields, &rec.CreatedAt, &s.ID, &s.TenantID, &s.BrandID, &s.SubjectID, &s.WrappedDEK, &s.Status, &s.ShreddedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read pii record: %w", err)
	}
	if err := json.Unmarshal(fields, &rec.Fields); err != nil {
		return nil, fmt.Errorf("decode pii record: %w", err)
	}
	return &rec, nil
}
