-- Staff password reset (closure item 41). Class B operational record. Only the
-- SHA-256 of a link's token is stored, so this table cannot be used to change
-- anyone's password.
CREATE TABLE identity.password_resets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    brand_id UUID NOT NULL,
    country_code VARCHAR(10),
    jurisdiction_code VARCHAR(50),
    data_residency_region VARCHAR(50),
    user_id UUID NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    kind VARCHAR(20) NOT NULL,
    token_hash VARCHAR(64) NOT NULL UNIQUE,
    status VARCHAR(20) NOT NULL DEFAULT 'Pending',
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by VARCHAR(255) NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by VARCHAR(255) NOT NULL,
    deleted_at TIMESTAMPTZ,
    deleted_by VARCHAR(255),
    correlation_id VARCHAR(255),
    causation_id VARCHAR(255),
    source_system VARCHAR(100) NOT NULL DEFAULT 'identity-tenancy',
    trace_id VARCHAR(255),
    evidence_id VARCHAR(255),
    CONSTRAINT chk_password_reset_kind CHECK (kind IN ('RESET', 'SETUP')),
    CONSTRAINT chk_password_reset_status CHECK (status IN ('Pending', 'Used', 'Cancelled', 'Failed'))
);
CREATE INDEX idx_password_resets_user ON identity.password_resets (user_id, created_at DESC);

ALTER TABLE identity.password_resets ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON identity.password_resets
    USING (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

-- A session that signed in at or before this moment cannot be refreshed. Set
-- by every password change, so it holds even when Redis could not be reached.
ALTER TABLE credential.authenticators ADD COLUMN sessions_valid_after TIMESTAMPTZ;
