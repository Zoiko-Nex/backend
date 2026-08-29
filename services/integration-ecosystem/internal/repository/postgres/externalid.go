package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/externalid"
)

// ExternalIDRepository backs the §9 External Identifier Registry.
type ExternalIDRepository struct {
	pool *pgxpool.Pool
}

// NewExternalIDRepository builds the repository over the given pool.
func NewExternalIDRepository(pool *pgxpool.Pool) *ExternalIDRepository {
	return &ExternalIDRepository{pool: pool}
}

const externalIDColumns = `mapping_id, tenant_id, partner_id, external_resource_type, external_id,
	       canonical_resource_type, canonical_id, COALESCE(connection_id::text, ''),
	       COALESCE(interface_id::text, ''), COALESCE(source_reference, ''),
	       COALESCE(mapping_version, ''), state, effective_from, effective_to, created_at`

func scanMapping(row pgx.Row) (*externalid.Mapping, error) {
	var (
		m     externalid.Mapping
		state string
	)
	err := row.Scan(&m.MappingID, &m.TenantID, &m.PartnerID, &m.ExternalResourceType, &m.ExternalID,
		&m.CanonicalResourceType, &m.CanonicalID, &m.ConnectionID, &m.InterfaceID,
		&m.SourceReference, &m.MappingVersion, &state, &m.EffectiveFrom, &m.EffectiveTo, &m.CreatedAt)
	if err != nil {
		return nil, err
	}
	m.State = externalid.State(state)
	return &m, nil
}

// Register records a new active mapping.
//
// INT-MAP-004 is enforced by uq_external_identifier_active rather than by a
// read-then-write here: two workers processing the same partner feed would both
// pass a prior existence check and one would silently overwrite the other. The
// unique index makes that impossible, and the violation is then read back to
// decide whether it was a genuine conflict or an idempotent repeat.
func (r *ExternalIDRepository) Register(ctx context.Context, m externalid.Mapping) (*externalid.Mapping, error) {
	db := GetQueryer(ctx, r.pool)
	tenantID := GetTenantID(ctx)

	row := db.QueryRow(ctx, `
		INSERT INTO integration.external_identifiers
		    (tenant_id, partner_id, external_resource_type, external_id,
		     canonical_resource_type, canonical_id, connection_id, interface_id,
		     source_reference, mapping_version, correlation_id, state)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6,
		        NULLIF($7,'')::uuid, NULLIF($8,'')::uuid, $9, $10, $11, 'ACTIVE')
		RETURNING `+externalIDColumns,
		tenantID, m.PartnerID, m.ExternalResourceType, m.ExternalID,
		m.CanonicalResourceType, m.CanonicalID, m.ConnectionID, m.InterfaceID,
		m.SourceReference, m.MappingVersion, nullIfEmpty(m.CorrelationID))

	created, err := scanMapping(row)
	if err == nil {
		return created, nil
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return nil, fmt.Errorf("register external identifier: %w", err)
	}

	// The external id is already claimed in this active partner scope. Whether
	// that is a conflict depends entirely on what it points at.
	existing, lookupErr := r.ResolveExternal(ctx, m.PartnerID, m.ExternalResourceType, m.ExternalID)
	if lookupErr != nil {
		return nil, fmt.Errorf("register external identifier: %w", lookupErr)
	}
	if existing.SameTargetAs(m) {
		// Same external id, same canonical resource: a partner feed replaying, not
		// a disagreement. Returned unchanged rather than rewritten, so the
		// original lineage and effective_from stand.
		return existing, nil
	}
	return nil, fmt.Errorf("%w: %s/%s is already bound to %s/%s",
		externalid.ErrConflict, m.ExternalResourceType, m.ExternalID,
		existing.CanonicalResourceType, existing.CanonicalID)
}

// ResolveExternal answers what a partner's identifier means here.
func (r *ExternalIDRepository) ResolveExternal(ctx context.Context, partnerID, resourceType, externalID string) (*externalid.Mapping, error) {
	db := GetQueryer(ctx, r.pool)

	row := db.QueryRow(ctx, `
		SELECT `+externalIDColumns+`
		  FROM integration.external_identifiers
		 WHERE tenant_id = $1::uuid AND partner_id = $2::uuid
		   AND external_resource_type = $3 AND external_id = $4
		   AND state = 'ACTIVE'`,
		GetTenantID(ctx), partnerID, resourceType, externalID)

	m, err := scanMapping(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, externalid.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("resolve external identifier: %w", err)
	}
	return m, nil
}

// ResolveCanonical answers what each partner calls one of our resources.
//
// This direction returns a list rather than a single row on purpose: several
// partners may each hold their own reference to the same order, and that is not
// a conflict. INT-MAP-001 constrains the other direction — one external id, one
// canonical resource.
func (r *ExternalIDRepository) ResolveCanonical(ctx context.Context, resourceType, canonicalID string) ([]externalid.Mapping, error) {
	db := GetQueryer(ctx, r.pool)

	rows, err := db.Query(ctx, `
		SELECT `+externalIDColumns+`
		  FROM integration.external_identifiers
		 WHERE tenant_id = $1::uuid AND canonical_resource_type = $2 AND canonical_id = $3
		   AND state = 'ACTIVE'
		 ORDER BY created_at DESC`,
		GetTenantID(ctx), resourceType, canonicalID)
	if err != nil {
		return nil, fmt.Errorf("resolve canonical identifier: %w", err)
	}
	defer rows.Close()

	out := make([]externalid.Mapping, 0)
	for rows.Next() {
		m, err := scanMapping(rows)
		if err != nil {
			return nil, fmt.Errorf("scan external identifier: %w", err)
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// Tombstone retires a mapping without deleting it (INT-LCM-007/008).
//
// The reason is appended to source_reference rather than given a column of its
// own: it belongs to the same lineage trail, and a tombstone with no explanation
// is the thing this is meant to avoid.
func (r *ExternalIDRepository) Tombstone(ctx context.Context, mappingID, reason string) (*externalid.Mapping, error) {
	db := GetQueryer(ctx, r.pool)

	row := db.QueryRow(ctx, `
		UPDATE integration.external_identifiers
		   SET state = 'TOMBSTONED',
		       effective_to = COALESCE(effective_to, NOW()),
		       source_reference = COALESCE(source_reference, '') || ' | tombstoned: ' || $3
		 WHERE mapping_id = $1::uuid AND tenant_id = $2::uuid AND state = 'ACTIVE'
		RETURNING `+externalIDColumns,
		mappingID, GetTenantID(ctx), reason)

	m, err := scanMapping(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, externalid.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("tombstone external identifier: %w", err)
	}
	return m, nil
}

// ListForPartner returns a partner's mappings, newest first. Tombstoned rows are
// included: the register is also the record of what a partner used to hold.
func (r *ExternalIDRepository) ListForPartner(ctx context.Context, partnerID string, limit int) ([]externalid.Mapping, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	db := GetQueryer(ctx, r.pool)

	rows, err := db.Query(ctx, `
		SELECT `+externalIDColumns+`
		  FROM integration.external_identifiers
		 WHERE tenant_id = $1::uuid AND partner_id = $2::uuid
		 ORDER BY created_at DESC
		 LIMIT $3`,
		GetTenantID(ctx), partnerID, limit)
	if err != nil {
		return nil, fmt.Errorf("list external identifiers: %w", err)
	}
	defer rows.Close()

	out := make([]externalid.Mapping, 0)
	for rows.Next() {
		m, err := scanMapping(rows)
		if err != nil {
			return nil, fmt.Errorf("scan external identifier: %w", err)
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

var _ externalid.Repository = (*ExternalIDRepository)(nil)
