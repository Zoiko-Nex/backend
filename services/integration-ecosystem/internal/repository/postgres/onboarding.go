package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/integration-ecosystem/internal/domain/onboarding"
)

// ─── Credential metadata (ED-2026-08 §4.4) ────────────────────────────────────

type credentialRepository struct {
	pool *pgxpool.Pool
}

func NewCredentialRepository(pool *pgxpool.Pool) onboarding.CredentialRepository {
	return &credentialRepository{pool: pool}
}

const credentialColumns = `
	credential_id, connector_id, tenant_id, data_residency_region,
	environment, credential_type, vault_path, fingerprint, COALESCE(hint_suffix,''),
	status, compromised_at, COALESCE(compromise_note,''),
	expires_at, last_used_at, rotated_at, COALESCE(replaces_credential_id::text,''),
	submitted_by, COALESCE(revoked_by,''), COALESCE(evidence_ref,''),
	COALESCE(correlation_id,''), created_at, updated_at, version`

func (r *credentialRepository) Create(ctx context.Context, c *onboarding.Credential) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `
		INSERT INTO integration.connector_credentials (
			credential_id, connector_id, tenant_id, data_residency_region,
			environment, credential_type, vault_path, fingerprint, hint_suffix,
			status, expires_at, replaces_credential_id, submitted_by,
			correlation_id, created_at, updated_at, version
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4,
			$5, $6, $7, $8, NULLIF($9,''),
			$10, $11, NULLIF($12,'')::uuid, $13,
			NULLIF($14,''), $15, $16, $17
		)`,
		c.CredentialID, c.ConnectorID, c.TenantID, c.DataResidencyRegion,
		c.Environment, c.CredentialType, c.VaultPath, c.Fingerprint, c.HintSuffix,
		c.Status, c.ExpiresAt, c.ReplacesCredentialID, c.SubmittedBy,
		c.CorrelationID, c.CreatedAt, c.UpdatedAt, c.Version,
	)
	return err
}

func (r *credentialRepository) GetActive(ctx context.Context, connectorID, environment string) (*onboarding.Credential, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, `
		SELECT `+credentialColumns+`
		FROM integration.connector_credentials
		WHERE connector_id = $1::uuid AND environment = $2
		  AND tenant_id = $3::uuid AND status = $4
	`, connectorID, environment, GetTenantID(ctx), onboarding.CredActive)
	return scanCredential(row)
}

func (r *credentialRepository) GetByID(ctx context.Context, credentialID string) (*onboarding.Credential, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, `
		SELECT `+credentialColumns+`
		FROM integration.connector_credentials
		WHERE credential_id = $1::uuid AND tenant_id = $2::uuid
	`, credentialID, GetTenantID(ctx))
	return scanCredential(row)
}

func (r *credentialRepository) ListByConnector(ctx context.Context, connectorID string) ([]onboarding.Credential, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT `+credentialColumns+`
		FROM integration.connector_credentials
		WHERE connector_id = $1::uuid AND tenant_id = $2::uuid
		ORDER BY created_at DESC
	`, connectorID, GetTenantID(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []onboarding.Credential
	for rows.Next() {
		c, err := scanCredential(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// MarkStatus records who transitioned a credential and why. §13.3 wants a
// compromise event evidenced, so the actor and note are not optional in practice.
func (r *credentialRepository) MarkStatus(ctx context.Context, credentialID, status, actor, note string) error {
	db := GetQueryer(ctx, r.pool)
	compromisedAt := (*time.Time)(nil)
	if status == onboarding.CredCompromised {
		now := time.Now().UTC()
		compromisedAt = &now
	}
	rotatedAt := (*time.Time)(nil)
	if status == onboarding.CredRotated {
		now := time.Now().UTC()
		rotatedAt = &now
	}

	tag, err := db.Exec(ctx, `
		UPDATE integration.connector_credentials SET
			status          = $1::text,
			revoked_by      = CASE WHEN $1::text IN ('REVOKED','COMPROMISED') THEN NULLIF($2,'') ELSE revoked_by END,
			compromise_note = COALESCE(NULLIF($3,''), compromise_note),
			compromised_at  = COALESCE($4, compromised_at),
			rotated_at      = COALESCE($5, rotated_at),
			updated_at      = NOW(),
			version         = version + 1
		WHERE credential_id = $6::uuid AND tenant_id = $7::uuid
	`, status, actor, note, compromisedAt, rotatedAt, credentialID, GetTenantID(ctx))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return onboarding.ErrCredentialNotFound
	}
	return nil
}

// TouchLastUsed is best-effort and runs on the pool: it must never join, or fail,
// the transaction of the provider call it describes.
//
// Scoped to the caller's tenant like every other credential query (#71): a
// credential id alone is not authority over another tenant's row. With no
// tenant in the context it matches nothing.
func (r *credentialRepository) TouchLastUsed(ctx context.Context, credentialID string, at time.Time) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE integration.connector_credentials
		SET last_used_at = $1
		WHERE credential_id = $2::uuid AND tenant_id = NULLIF($3, '')::uuid
	`, at.UTC(), credentialID, GetTenantID(ctx))
	return err
}

func scanCredential(s scanner) (*onboarding.Credential, error) {
	c := &onboarding.Credential{}
	var compromisedAt, expiresAt, lastUsedAt, rotatedAt *time.Time
	err := s.Scan(
		&c.CredentialID, &c.ConnectorID, &c.TenantID, &c.DataResidencyRegion,
		&c.Environment, &c.CredentialType, &c.VaultPath, &c.Fingerprint, &c.HintSuffix,
		&c.Status, &compromisedAt, &c.CompromiseNote,
		&expiresAt, &lastUsedAt, &rotatedAt, &c.ReplacesCredentialID,
		&c.SubmittedBy, &c.RevokedBy, &c.EvidenceRef,
		&c.CorrelationID, &c.CreatedAt, &c.UpdatedAt, &c.Version,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.CompromisedAt = compromisedAt
	c.ExpiresAt = expiresAt
	c.LastUsedAt = lastUsedAt
	c.RotatedAt = rotatedAt
	return c, nil
}

// ─── Maker–checker activation (ED-2026-08 §10) ────────────────────────────────

type activationRepository struct {
	pool *pgxpool.Pool
}

func NewActivationRepository(pool *pgxpool.Pool) onboarding.ActivationRepository {
	return &activationRepository{pool: pool}
}

const activationColumns = `
	activation_id, connector_id, tenant_id, environment,
	maker_identity, maker_at, COALESCE(adapter_version,''),
	qualification_status, COALESCE(qualification_suite,''), COALESCE(qualification_digest,''),
	qualification_at, COALESCE(qualification_override_reason,''), approvals_complete,
	COALESCE(checker_identity,''), checked_at, COALESCE(checker_override_reason,''), state, COALESCE(reject_reason,''),
	COALESCE(evidence_ref,''), COALESCE(correlation_id,''),
	created_at, updated_at, version`

func (r *activationRepository) Create(ctx context.Context, a *onboarding.Activation) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `
		INSERT INTO integration.connector_activations (
			activation_id, connector_id, tenant_id, environment,
			maker_identity, maker_at, adapter_version,
			qualification_status, state, correlation_id,
			created_at, updated_at, version
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4,
			$5, $6, NULLIF($7,''),
			$8, $9, NULLIF($10,''), $11, $12, $13
		)`,
		a.ActivationID, a.ConnectorID, a.TenantID, a.Environment,
		a.MakerIdentity, a.MakerAt, a.AdapterVersion,
		a.QualificationStatus, a.State, a.CorrelationID,
		a.CreatedAt, a.UpdatedAt, a.Version,
	)
	if isUniqueViolation(err) {
		return onboarding.ErrActivationAlreadyOpen
	}
	return err
}

func (r *activationRepository) GetByID(ctx context.Context, activationID string) (*onboarding.Activation, error) {
	db := GetQueryer(ctx, r.pool)
	row := db.QueryRow(ctx, `
		SELECT `+activationColumns+`
		FROM integration.connector_activations
		WHERE activation_id = $1::uuid AND tenant_id = $2::uuid
	`, activationID, GetTenantID(ctx))
	a, err := scanActivation(row)
	if err != nil || a == nil {
		return a, err
	}
	// Approvals are always loaded with the activation: CanActivate cannot be
	// evaluated without them, and returning a half-populated aggregate invites a
	// caller to check an incomplete approval set.
	approvals, err := r.ListApprovals(ctx, activationID)
	if err != nil {
		return nil, err
	}
	a.Approvals = approvals
	return a, nil
}

func (r *activationRepository) ListByConnector(ctx context.Context, connectorID string) ([]onboarding.Activation, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT `+activationColumns+`
		FROM integration.connector_activations
		WHERE connector_id = $1::uuid AND tenant_id = $2::uuid
		ORDER BY created_at DESC
	`, connectorID, GetTenantID(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []onboarding.Activation
	for rows.Next() {
		a, err := scanActivation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		approvals, err := r.ListApprovals(ctx, out[i].ActivationID)
		if err != nil {
			return nil, err
		}
		out[i].Approvals = approvals
	}
	return out, nil
}

func (r *activationRepository) Update(ctx context.Context, a *onboarding.Activation) error {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `
		UPDATE integration.connector_activations SET
			qualification_status = $1,
			qualification_suite  = NULLIF($2,''),
			qualification_digest = NULLIF($3,''),
			qualification_at     = $4,
			approvals_complete   = $5,
			checker_identity     = NULLIF($6,''),
			checked_at           = $7,
			state                = $8,
			reject_reason        = NULLIF($9,''),
			evidence_ref         = NULLIF($10,''),
			qualification_override_reason = NULLIF($14,''),
			checker_override_reason       = NULLIF($15,''),
			updated_at           = NOW(),
			version              = version + 1
		WHERE activation_id = $11::uuid AND tenant_id = $12::uuid AND version = $13
	`,
		a.QualificationStatus, a.QualificationSuite, a.QualificationDigest, a.QualificationAt,
		a.ApprovalsComplete, a.CheckerIdentity, a.CheckedAt, a.State, a.RejectReason,
		a.EvidenceRef, a.ActivationID, a.TenantID, a.Version,
		a.QualificationOverride, a.CheckerOverride,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		// Either the row moved under us or the CHECK constraint refused a
		// self-approved activation. Both are worth surfacing rather than silently
		// reporting success.
		return errors.New("activation update failed: not found, version conflict, or maker/checker constraint violated")
	}
	a.Version++
	return nil
}

func (r *activationRepository) AddApproval(ctx context.Context, ap *onboarding.Approval) error {
	db := GetQueryer(ctx, r.pool)
	// One decision per role per activation: a second submission for the same role
	// replaces it rather than stacking, so the latest decision is authoritative.
	_, err := db.Exec(ctx, `
		INSERT INTO integration.connector_activation_approvals (
			activation_id, tenant_id, approval_role, approver_identity,
			decision, note, evidence_ref, decided_at, override_reason
		) VALUES ($1::uuid, $2::uuid, $3, $4, $5, NULLIF($6,''), NULLIF($7,''), $8, NULLIF($9,''))
		ON CONFLICT (activation_id, approval_role) DO UPDATE SET
			approver_identity = EXCLUDED.approver_identity,
			decision          = EXCLUDED.decision,
			note              = EXCLUDED.note,
			evidence_ref      = EXCLUDED.evidence_ref,
			decided_at        = EXCLUDED.decided_at,
			override_reason   = EXCLUDED.override_reason
	`,
		ap.ActivationID, ap.TenantID, ap.ApprovalRole, ap.ApproverIdentity,
		ap.Decision, ap.Note, ap.EvidenceRef, ap.DecidedAt, ap.Override,
	)
	return err
}

func (r *activationRepository) ListApprovals(ctx context.Context, activationID string) ([]onboarding.Approval, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT approval_id, activation_id, tenant_id, approval_role,
		       approver_identity, decision, COALESCE(note,''), COALESCE(evidence_ref,''), decided_at,
		       COALESCE(override_reason,'')
		FROM integration.connector_activation_approvals
		WHERE activation_id = $1::uuid AND tenant_id = $2::uuid
		ORDER BY decided_at
	`, activationID, GetTenantID(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []onboarding.Approval
	for rows.Next() {
		ap := onboarding.Approval{}
		if err := rows.Scan(&ap.ApprovalID, &ap.ActivationID, &ap.TenantID, &ap.ApprovalRole,
			&ap.ApproverIdentity, &ap.Decision, &ap.Note, &ap.EvidenceRef, &ap.DecidedAt, &ap.Override); err != nil {
			return nil, err
		}
		out = append(out, ap)
	}
	return out, rows.Err()
}

func scanActivation(s scanner) (*onboarding.Activation, error) {
	a := &onboarding.Activation{}
	var qualAt, checkedAt *time.Time
	err := s.Scan(
		&a.ActivationID, &a.ConnectorID, &a.TenantID, &a.Environment,
		&a.MakerIdentity, &a.MakerAt, &a.AdapterVersion,
		&a.QualificationStatus, &a.QualificationSuite, &a.QualificationDigest,
		&qualAt, &a.QualificationOverride, &a.ApprovalsComplete,
		&a.CheckerIdentity, &checkedAt, &a.CheckerOverride, &a.State, &a.RejectReason,
		&a.EvidenceRef, &a.CorrelationID,
		&a.CreatedAt, &a.UpdatedAt, &a.Version,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a.QualificationAt = qualAt
	a.CheckedAt = checkedAt
	return a, nil
}
