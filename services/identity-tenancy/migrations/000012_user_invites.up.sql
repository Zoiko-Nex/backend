-- User invitations: an admin issues a tokenized invite; the invitee follows
-- the emailed link to set a password and activate their account. Only the
-- SHA-256 hash of the token is stored (never the raw token) so a DB leak
-- cannot be replayed. Class B operational record; state-machine controlled.
CREATE TABLE IF NOT EXISTS identity.user_invites (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    brand_id UUID NOT NULL,
    country_code VARCHAR(10) NOT NULL DEFAULT 'US',
    jurisdiction_code VARCHAR(50) NOT NULL DEFAULT 'US-CA',
    data_residency_region VARCHAR(50) NOT NULL DEFAULT 'us-east-1',
    email VARCHAR(255) NOT NULL,
    full_name VARCHAR(255) NOT NULL,
    token_hash VARCHAR(64) NOT NULL, -- SHA-256 hex
    status VARCHAR(50) NOT NULL DEFAULT 'Pending',
    invited_by UUID,
    expires_at TIMESTAMP WITH TIME ZONE NOT NULL,
    accepted_at TIMESTAMP WITH TIME ZONE,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by VARCHAR(255) DEFAULT 'SYSTEM',
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(255) DEFAULT 'SYSTEM',
    deleted_at TIMESTAMP WITH TIME ZONE,
    deleted_by VARCHAR(255),
    correlation_id VARCHAR(255),
    causation_id VARCHAR(255),
    source_system VARCHAR(100) DEFAULT 'identity-tenancy',
    trace_id VARCHAR(255),
    evidence_id VARCHAR(255),
    CONSTRAINT chk_invite_status CHECK (status IN ('Pending', 'Accepted', 'Revoked', 'Expired'))
);

-- Token lookup on the acceptance path is by hash and must be unique.
CREATE UNIQUE INDEX IF NOT EXISTS idx_user_invites_token ON identity.user_invites (token_hash);
CREATE INDEX IF NOT EXISTS idx_user_invites_tenant_email ON identity.user_invites (tenant_id, LOWER(email));

-- Tenant isolation, consistent with migration 000008. The service connects as
-- the schema owner (bypasses RLS); this is defence-in-depth. The acceptance
-- endpoint resolves the invite by unique token_hash, not by tenant context.
ALTER TABLE identity.user_invites ENABLE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON identity.user_invites
    USING (tenant_id = current_setting('app.current_tenant_id', true)::uuid);
