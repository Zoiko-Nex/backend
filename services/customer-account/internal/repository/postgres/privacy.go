package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/customer-account/internal/domain/privacy"
)

type privacyRepository struct{ pool *pgxpool.Pool }

// NewPrivacyRepository stores privacy requests and legal holds (migration 000019).
func NewPrivacyRepository(pool *pgxpool.Pool) privacy.Repository {
	return &privacyRepository{pool: pool}
}

func (r *privacyRepository) q(ctx context.Context) Queryer { return GetQueryer(ctx, r.pool) }

// unique turns a broken unique index into the given error.
func unique(err, taken error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return taken
	}
	return err
}

func (r *privacyRepository) Add(ctx context.Context, x *privacy.Request) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO customer.privacy_requests (request_id, tenant_id, brand_id, customer_id, kind, status, received_on, due_on,
			check_id, checked_by, evidence_id, correlation_id, created_by, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7::date, $8::date, $9::uuid, $10, $11, $12, $13, $14, $14)`,
		x.ID, x.TenantID, x.BrandID, x.CustomerID, x.Kind, x.Status, x.ReceivedOn, x.DueOn, nullStr(x.CheckID), x.CheckedBy, x.EvidenceID,
		nullStr(GetCorrelationID(ctx)), x.CreatedBy, x.CreatedAt)
	return unique(err, privacy.ErrExists)
}

const privacySelect = `SELECT x.request_id::text, x.tenant_id::text, x.brand_id::text, x.customer_id::text, COALESCE(p.masked_name, ''), x.kind, x.status,
		x.received_on::text, x.due_on::text, COALESCE(x.check_id::text, ''), x.check_id IS NOT NULL, x.checked_by, x.exported_at, x.exported_by,
		x.export_missing, x.erased_at, x.erased_by, x.refusal, x.note, x.closed_at, x.closed_by, x.evidence_id, x.version, x.created_by, x.created_at
	FROM customer.privacy_requests x
	JOIN customer.customers c ON c.customer_id = x.customer_id AND c.tenant_id = x.tenant_id
	LEFT JOIN customer.parties p ON p.party_id = c.party_id AND p.tenant_id = c.tenant_id WHERE `

func scanPrivacy(row pgx.Row) (*privacy.Request, error) {
	var x privacy.Request
	return &x, row.Scan(&x.ID, &x.TenantID, &x.BrandID, &x.CustomerID, &x.Customer, &x.Kind, &x.Status, &x.ReceivedOn, &x.DueOn, &x.CheckID, &x.Verified,
		&x.CheckedBy, &x.ExportedAt, &x.ExportedBy, &x.ExportMissing, &x.ErasedAt, &x.ErasedBy, &x.Refusal, &x.Note, &x.ClosedAt, &x.ClosedBy,
		&x.EvidenceID, &x.Version, &x.CreatedBy, &x.CreatedAt)
}

func (r *privacyRepository) Lock(ctx context.Context, tenantID, id string) (*privacy.Request, error) {
	x, err := one(r.q(ctx).QueryRow(ctx, privacySelect+`x.tenant_id = $1::uuid AND x.request_id = $2::uuid FOR UPDATE OF x`, tenantID, id), scanPrivacy)
	if err == nil && x == nil {
		return nil, privacy.ErrNotFound
	}
	return x, err
}

func (r *privacyRepository) Save(ctx context.Context, x *privacy.Request) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE customer.privacy_requests SET status = $3, check_id = $4::uuid, checked_by = $5, exported_at = $6, exported_by = $7,
			export_missing = $8, erased_at = $9, erased_by = $10, refusal = $11, note = $12, closed_at = $13, closed_by = $14, evidence_id = $15,
			version = version + 1, updated_at = NOW()
		WHERE tenant_id = $1::uuid AND request_id = $2::uuid AND version = $16`,
		x.TenantID, x.ID, x.Status, nullStr(x.CheckID), x.CheckedBy, x.ExportedAt, x.ExportedBy, x.ExportMissing, x.ErasedAt, x.ErasedBy, x.Refusal, x.Note,
		x.ClosedAt, x.ClosedBy, x.EvidenceID, x.Version)
	if err != nil {
		return fmt.Errorf("save privacy request: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return privacy.ErrState
	}
	x.Version++
	return nil
}

func (r *privacyRepository) OfCustomer(ctx context.Context, tenantID, customerID string) ([]privacy.Request, error) {
	rows, err := r.q(ctx).Query(ctx, privacySelect+`x.tenant_id = $1::uuid AND x.customer_id = $2::uuid ORDER BY x.created_at DESC`, tenantID, customerID)
	return many(rows, err, scanPrivacy)
}

func (r *privacyRepository) Waiting(ctx context.Context, tenantID string) ([]privacy.Request, error) {
	rows, err := r.q(ctx).Query(ctx, privacySelect+`x.tenant_id = $1::uuid AND x.status IN ('OPEN','CARRIER')
		ORDER BY x.due_on, x.created_at LIMIT 200`, tenantID)
	return many(rows, err, scanPrivacy)
}

func (r *privacyRepository) Holds(ctx context.Context, tenantID, customerID string) ([]privacy.Hold, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT hold_id::text, reason, placed_by, placed_at, lift_reason, lifted_by, lifted_at, evidence_id
		FROM customer.legal_holds WHERE tenant_id = $1::uuid AND customer_id = $2::uuid ORDER BY placed_at DESC`, tenantID, customerID)
	return many(rows, err, func(row pgx.Row) (*privacy.Hold, error) {
		var h privacy.Hold
		return &h, row.Scan(&h.ID, &h.Reason, &h.PlacedBy, &h.PlacedAt, &h.LiftReason, &h.LiftedBy, &h.LiftedAt, &h.EvidenceID)
	})
}

func (r *privacyRepository) Held(ctx context.Context, tenantID, partyID string) (held bool, err error) {
	err = r.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM customer.legal_holds h JOIN customer.customers c ON c.customer_id = h.customer_id AND c.tenant_id = h.tenant_id
		WHERE h.tenant_id = $1::uuid AND c.party_id = $2::uuid AND h.lifted_at IS NULL)`, tenantID, partyID).Scan(&held)
	return held, err
}

func (r *privacyRepository) AddHold(ctx context.Context, tenantID, brandID, customerID string, h *privacy.Hold) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO customer.legal_holds (hold_id, tenant_id, brand_id, customer_id, reason, placed_by, placed_at, evidence_id, correlation_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9)`,
		h.ID, tenantID, brandID, customerID, h.Reason, h.PlacedBy, h.PlacedAt, h.EvidenceID, nullStr(GetCorrelationID(ctx)))
	return unique(err, privacy.ErrHoldExists)
}

func (r *privacyRepository) LiftHold(ctx context.Context, tenantID, customerID string, h *privacy.Hold) error {
	tag, err := r.q(ctx).Exec(ctx, `UPDATE customer.legal_holds SET lift_reason = $4, lifted_by = $5, lifted_at = $6, evidence_id = $7
		WHERE tenant_id = $1::uuid AND customer_id = $2::uuid AND hold_id = $3::uuid AND lifted_at IS NULL`,
		tenantID, customerID, h.ID, h.LiftReason, h.LiftedBy, h.LiftedAt, h.EvidenceID)
	if err == nil && tag.RowsAffected() != 1 {
		return privacy.ErrNotFound
	}
	return err
}

func (r *privacyRepository) SecondPerson(ctx context.Context, tenantID string) (required bool, err error) {
	err = r.q(ctx).QueryRow(ctx, `SELECT second_person_required FROM customer.privacy_settings WHERE tenant_id = $1::uuid`, tenantID).Scan(&required)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	return required, err
}

func (r *privacyRepository) SaveSecondPerson(ctx context.Context, tenantID string, required bool, actor, evidenceID string) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO customer.privacy_settings (tenant_id, second_person_required, evidence_id, updated_by) VALUES ($1::uuid, $2, $3, $4)
		ON CONFLICT (tenant_id) DO UPDATE SET second_person_required = $2, evidence_id = $3, updated_by = $4, updated_at = NOW()`, tenantID, required, evidenceID, actor)
	return err
}
