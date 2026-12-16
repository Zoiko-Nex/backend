package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
)

// MappingRepository backs the INT-ARC-012 mapping registry.
type MappingRepository struct {
	pool *pgxpool.Pool
}

// NewMappingRepository builds the repository over the given pool.
func NewMappingRepository(pool *pgxpool.Pool) *MappingRepository {
	return &MappingRepository{pool: pool}
}

// definitionColumns is for SELECTs, which alias the table as m.
const definitionColumns = `m.mapping_id, m.tenant_id, COALESCE(m.connector_id::text, ''),
	       m.mapping_name, m.version, COALESCE(m.mapping_spec_url, ''),
	       COALESCE(m.mapping_spec_hash, ''), m.is_registered, m.is_active,
	       COALESCE(m.created_by, ''), COALESCE(m.registered_by, ''),
	       m.registered_at, m.created_at, COALESCE(m.registration_override_reason, ''),
	       (SELECT COUNT(*) FROM integration.integration_mapping_entries e
	         WHERE e.mapping_id = m.mapping_id AND e.is_active)`

// definitionReturning is the same projection for a RETURNING clause, which has
// no alias to qualify with. Written out rather than derived by string surgery:
// two readable lists beat one list and a rewrite function nobody trusts.
const definitionReturning = `mapping_id, tenant_id, COALESCE(connector_id::text, ''),
	       mapping_name, version, COALESCE(mapping_spec_url, ''),
	       COALESCE(mapping_spec_hash, ''), is_registered, is_active,
	       COALESCE(created_by, ''), COALESCE(registered_by, ''),
	       registered_at, created_at, COALESCE(registration_override_reason, ''),
	       (SELECT COUNT(*) FROM integration.integration_mapping_entries e
	         WHERE e.mapping_id = integration_mapping_versions.mapping_id AND e.is_active)`

func scanDefinition(row pgx.Row) (*dommap.Definition, error) {
	var d dommap.Definition
	err := row.Scan(&d.MappingID, &d.TenantID, &d.ConnectorID, &d.Name, &d.Version,
		&d.SpecURL, &d.SpecHash, &d.IsRegistered, &d.IsActive,
		&d.CreatedBy, &d.RegisteredBy, &d.RegisteredAt, &d.CreatedAt, &d.RegistrationOverrideReason, &d.EntryCount)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// CreateDefinition records a new mapping version, unregistered.
//
// There is no parameter to create one already registered. Registration is an
// attestation by a second identity (INT-MON-006), and a mapping that arrived
// pre-registered would be an attestation nobody made.
//
// A named connector must belong to the caller's tenant (issue #71). The check
// is part of the INSERT (INSERT … SELECT from the tenant's own connector row),
// so there is no window between checking and writing, and a connector of
// another tenant is indistinguishable from one that does not exist: both are
// dommap.ErrConnectorNotFound and nothing is written. The single-column
// foreign key alone would accept another tenant's connector id.
func (r *MappingRepository) CreateDefinition(ctx context.Context, d dommap.Definition) (*dommap.Definition, error) {
	db := GetQueryer(ctx, r.pool)

	var row pgx.Row
	if d.ConnectorID == "" {
		// A tenant-wide mapping, attached to no connector.
		row = db.QueryRow(ctx, `
			INSERT INTO integration.integration_mapping_versions
			    (tenant_id, connector_id, mapping_name, version, mapping_spec_url,
			     mapping_spec_hash, is_registered, is_active, created_by)
			VALUES ($1::uuid, NULL, $2, $3, NULLIF($4,''), NULLIF($5,''), FALSE, TRUE, $6)
			RETURNING `+definitionReturning,
			GetTenantID(ctx), d.Name, d.Version, d.SpecURL, d.SpecHash, d.CreatedBy)
	} else {
		if !isUUID(d.ConnectorID) {
			// Not an id at all; the ::uuid cast would otherwise fail as a 500.
			return nil, dommap.ErrConnectorNotFound
		}
		row = db.QueryRow(ctx, `
			INSERT INTO integration.integration_mapping_versions
			    (tenant_id, connector_id, mapping_name, version, mapping_spec_url,
			     mapping_spec_hash, is_registered, is_active, created_by)
			SELECT c.tenant_id, c.connector_id, $3, $4, NULLIF($5,''), NULLIF($6,''), FALSE, TRUE, $7
			  FROM integration.connectors c
			 WHERE c.connector_id = $2::uuid AND c.tenant_id = $1::uuid
			RETURNING `+definitionReturning,
			GetTenantID(ctx), d.ConnectorID, d.Name, d.Version, d.SpecURL, d.SpecHash, d.CreatedBy)
	}

	created, err := scanDefinition(row)
	if errors.Is(err, pgx.ErrNoRows) {
		// The SELECT found no connector of this tenant with that id.
		return nil, dommap.ErrConnectorNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return nil, fmt.Errorf("%w: %q at version %q", dommap.ErrVersionExists, d.Name, d.Version)
	}
	if err != nil {
		return nil, fmt.Errorf("create mapping definition: %w", err)
	}
	return created, nil
}

// isUUID reports whether s has the 8-4-4-4-12 hex form a ::uuid cast accepts
// without error.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}
	return true
}

// GetDefinition loads one mapping, tenant-scoped.
func (r *MappingRepository) GetDefinition(ctx context.Context, mappingID string) (*dommap.Definition, error) {
	db := GetQueryer(ctx, r.pool)

	row := db.QueryRow(ctx, `
		SELECT `+definitionColumns+`
		  FROM integration.integration_mapping_versions m
		 WHERE m.mapping_id = $1::uuid AND m.tenant_id = $2::uuid`,
		mappingID, GetTenantID(ctx))

	d, err := scanDefinition(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get mapping definition: %w", err)
	}
	return d, nil
}

// ListDefinitions returns a connector's mappings, or the tenant's if no
// connector is given.
func (r *MappingRepository) ListDefinitions(ctx context.Context, connectorID string) ([]dommap.Definition, error) {
	db := GetQueryer(ctx, r.pool)

	rows, err := db.Query(ctx, `
		SELECT `+definitionColumns+`
		  FROM integration.integration_mapping_versions m
		 WHERE m.tenant_id = $1::uuid
		   AND ($2 = '' OR m.connector_id = $2::uuid)
		 ORDER BY m.mapping_name, m.version DESC`,
		GetTenantID(ctx), connectorID)
	if err != nil {
		return nil, fmt.Errorf("list mapping definitions: %w", err)
	}
	defer rows.Close()

	out := make([]dommap.Definition, 0)
	for rows.Next() {
		d, err := scanDefinition(rows)
		if err != nil {
			return nil, fmt.Errorf("scan mapping definition: %w", err)
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// Register attests a mapping is fit for production.
//
// The domain decides whether it may be registered; this performs it in one
// transaction so a concurrent second registration cannot also succeed and
// overwrite the first attribution.
func (r *MappingRepository) Register(ctx context.Context, mappingID, registrar, overrideReason string) (*dommap.Definition, error) {
	existing, err := r.GetDefinition(ctx, mappingID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, dommap.ErrNoMapping
	}
	if err := dommap.CanRegister(*existing, registrar, overrideReason); err != nil {
		return nil, err
	}

	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, `
		UPDATE integration.integration_mapping_versions
		   SET is_registered = TRUE, registered_by = $3, registered_at = NOW(),
		       registration_override_reason = NULLIF(BTRIM($4), '')
		 WHERE mapping_id = $1::uuid AND tenant_id = $2::uuid AND is_registered = FALSE
		RETURNING `+definitionReturning,
		mappingID, GetTenantID(ctx), registrar, overrideReason)

	registered, err := scanDefinition(row)
	if errors.Is(err, pgx.ErrNoRows) {
		// Lost the race: someone else registered it between the read and the write.
		return nil, dommap.ErrAlreadyRegistered
	}
	if err != nil {
		return nil, fmt.Errorf("register mapping: %w", err)
	}
	return registered, nil
}

// AddEntries adds translation pairs.
//
// Entries may be added to a registered mapping, and that is deliberate: a
// provider's catalogue grows, and forcing a new mapping version for every new
// plan would mean either a version explosion or people editing entries in place.
// What a registered mapping does not allow is changing an existing pair —
// Deactivate then add, so the previous translation stays on the record.
func (r *MappingRepository) AddEntries(ctx context.Context, mappingID, actor string, entries []dommap.Entry) ([]dommap.Entry, error) {
	if len(entries) == 0 {
		return nil, dommap.ErrIncomplete
	}
	definition, err := r.GetDefinition(ctx, mappingID)
	if err != nil {
		return nil, err
	}
	if definition == nil {
		return nil, dommap.ErrNoMapping
	}

	db := GetQueryer(ctx, r.pool)
	out := make([]dommap.Entry, 0, len(entries))

	for _, entry := range entries {
		if err := entry.Validate(); err != nil {
			return nil, fmt.Errorf("%s → %s: %w", entry.CanonicalValue, entry.ProviderValue, err)
		}

		var created dommap.Entry
		var kind string
		row := db.QueryRow(ctx, `
			INSERT INTO integration.integration_mapping_entries
			    (mapping_id, tenant_id, entry_kind, canonical_value, provider_value,
			     notes, is_active, created_by, correlation_id)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, NULLIF($6,''), TRUE, $7, $8)
			RETURNING entry_id, mapping_id, tenant_id, entry_kind, canonical_value,
			          provider_value, COALESCE(notes,''), is_active,
			          COALESCE(created_by,''), created_at`,
			mappingID, GetTenantID(ctx), string(entry.Kind), entry.CanonicalValue,
			entry.ProviderValue, entry.Notes, actor, nullIfEmpty(GetCorrelationID(ctx)))

		err := row.Scan(&created.EntryID, &created.MappingID, &created.TenantID, &kind,
			&created.CanonicalValue, &created.ProviderValue, &created.Notes,
			&created.IsActive, &created.CreatedBy, &created.CreatedAt)

		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			// One of the two unique indexes. Which one matters to the caller: a
			// forward collision means the canonical value is already mapped, a
			// reverse collision means the provider value is — and the second is the
			// one people do not expect.
			switch pgErr.ConstraintName {
			case "uq_mapping_entry_reverse":
				return nil, fmt.Errorf("%w: provider value %q is already mapped from a different "+
					"canonical value, so reading it back could not say which one",
					dommap.ErrAmbiguous, entry.ProviderValue)
			default:
				return nil, fmt.Errorf("%w: %q is already mapped in this definition",
					dommap.ErrAmbiguous, entry.CanonicalValue)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("add mapping entry: %w", err)
		}
		created.Kind = dommap.Kind(kind)
		out = append(out, created)
	}
	return out, nil
}

// ListEntries returns a mapping's active entries, optionally of one kind.
func (r *MappingRepository) ListEntries(ctx context.Context, mappingID string, kind dommap.Kind) ([]dommap.Entry, error) {
	db := GetQueryer(ctx, r.pool)

	rows, err := db.Query(ctx, `
		SELECT entry_id, mapping_id, tenant_id, entry_kind, canonical_value,
		       provider_value, COALESCE(notes,''), is_active,
		       COALESCE(created_by,''), created_at
		  FROM integration.integration_mapping_entries
		 WHERE mapping_id = $1::uuid AND tenant_id = $2::uuid AND is_active
		   AND ($3 = '' OR entry_kind = $3)
		 ORDER BY entry_kind, canonical_value`,
		mappingID, GetTenantID(ctx), string(kind))
	if err != nil {
		return nil, fmt.Errorf("list mapping entries: %w", err)
	}
	defer rows.Close()

	out := make([]dommap.Entry, 0)
	for rows.Next() {
		var e dommap.Entry
		var entryKind string
		if err := rows.Scan(&e.EntryID, &e.MappingID, &e.TenantID, &entryKind,
			&e.CanonicalValue, &e.ProviderValue, &e.Notes, &e.IsActive,
			&e.CreatedBy, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan mapping entry: %w", err)
		}
		e.Kind = dommap.Kind(entryKind)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Deactivate retires an entry without deleting it.
//
// A mapping that was once in force is what explains a historical translation —
// why an invoice from March says what it says. Deleting the row would make that
// unanswerable (INT-MAP-006 lineage).
func (r *MappingRepository) Deactivate(ctx context.Context, entryID, actor string) error {
	db := GetQueryer(ctx, r.pool)

	tag, err := db.Exec(ctx, `
		UPDATE integration.integration_mapping_entries
		   SET is_active = FALSE,
		       notes = COALESCE(notes,'') || ' | deactivated by ' || $3
		 WHERE entry_id = $1::uuid AND tenant_id = $2::uuid AND is_active`,
		entryID, GetTenantID(ctx), actor)
	if err != nil {
		return fmt.Errorf("deactivate mapping entry: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return dommap.ErrNoMapping
	}
	return nil
}

// ResolveForward translates a canonical value to a provider value.
//
// The is_registered condition is in the query, not a check afterwards. INT-ARC-012
// makes an unregistered mapping a certification failure, and putting the
// condition in SQL means a caller cannot resolve through one by forgetting to
// look.
func (r *MappingRepository) ResolveForward(ctx context.Context, connectorID string, kind dommap.Kind, canonicalValue string) (string, error) {
	return r.resolve(ctx, connectorID, kind, `e.canonical_value = $4`, `e.provider_value`, canonicalValue)
}

// ResolveReverse translates a provider value back to a canonical one.
func (r *MappingRepository) ResolveReverse(ctx context.Context, connectorID string, kind dommap.Kind, providerValue string) (string, error) {
	return r.resolve(ctx, connectorID, kind, `e.provider_value = $4`, `e.canonical_value`, providerValue)
}

func (r *MappingRepository) resolve(ctx context.Context, connectorID string, kind dommap.Kind, predicate, projection, value string) (string, error) {
	db := GetQueryer(ctx, r.pool)

	rows, err := db.Query(ctx, `
		SELECT `+projection+`
		  FROM integration.integration_mapping_entries e
		  JOIN integration.integration_mapping_versions m ON m.mapping_id = e.mapping_id
		 WHERE e.tenant_id = $1::uuid
		   AND m.connector_id = $2::uuid
		   AND e.entry_kind = $3
		   AND `+predicate+`
		   AND e.is_active
		   AND m.is_active
		   AND m.is_registered
		 LIMIT 2`,
		GetTenantID(ctx), connectorID, string(kind), value)
	if err != nil {
		return "", fmt.Errorf("resolve mapping: %w", err)
	}
	defer rows.Close()

	var found []string
	for rows.Next() {
		var resolved string
		if err := rows.Scan(&resolved); err != nil {
			return "", fmt.Errorf("scan resolved mapping: %w", err)
		}
		found = append(found, resolved)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}

	switch len(found) {
	case 0:
		return "", fmt.Errorf("%w: %s %q on connector %s", dommap.ErrNoMapping, kind, value, connectorID)
	case 1:
		return found[0], nil
	default:
		// LIMIT 2 exists to detect this rather than to bound the result. The unique
		// indexes make it unreachable within one mapping version; two registered
		// versions for the same connector could still both carry the value, and
		// picking one would be a guess about which is in force.
		return "", fmt.Errorf("%w: %s %q resolves through more than one registered mapping", dommap.ErrAmbiguous, kind, value)
	}
}

var _ dommap.Repository = (*MappingRepository)(nil)
