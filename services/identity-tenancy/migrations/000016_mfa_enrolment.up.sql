-- Real TOTP (Google Authenticator) multi-factor authentication.
--
-- credential.authenticators already carried an mfa_secret column, but nothing
-- ever wrote it and nothing ever read it: enrolment did not exist, login never
-- challenged, and POST /v1/sessions/mfa was a 501 stub. The console's "MFA
-- enforcement" toggle was a hardcoded div. This adds the state the flow needs.

-- A secret that has been generated and shown as a QR code but not yet proved
-- by a valid code lives in mfa_pending_secret, NOT mfa_secret. Writing straight
-- to mfa_secret would mean an enrolment abandoned halfway — the QR scanned but
-- the confirming code never entered, or entered wrong — leaves the account
-- demanding codes from an authenticator entry the user does not have, locking
-- them out of their own account with no way back.
ALTER TABLE credential.authenticators
    ADD COLUMN IF NOT EXISTS mfa_pending_secret VARCHAR(255),
    ADD COLUMN IF NOT EXISTS mfa_pending_started_at TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS mfa_enrolled_at TIMESTAMP WITH TIME ZONE;

-- MFA is active only when BOTH the secret and the enrolment timestamp are set.
-- Either alone is a half-written enrolment and must not challenge anyone.
COMMENT ON COLUMN credential.authenticators.mfa_enrolled_at IS
    'Set when a TOTP code proved the pending secret. MFA is active iff mfa_secret IS NOT NULL AND mfa_enrolled_at IS NOT NULL.';

-- Recovery codes: the answer to a lost or wiped phone. Stored as SHA-256
-- hashes, never plaintext — they are password-equivalent, and a leaked table
-- of them is a leaked table of second factors. They are shown exactly once, at
-- activation.
CREATE TABLE IF NOT EXISTS credential.mfa_recovery_codes (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    authenticator_id UUID NOT NULL REFERENCES credential.authenticators(id) ON DELETE CASCADE,
    code_hash VARCHAR(64) NOT NULL,
    used_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_mfa_recovery_auth ON credential.mfa_recovery_codes (authenticator_id) WHERE used_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_mfa_recovery_hash ON credential.mfa_recovery_codes (authenticator_id, code_hash);

-- Step-up challenges bind "this password was correct" to "now prove the second
-- factor". Without a stored, single-use, short-lived challenge, POST
-- /v1/sessions/mfa has nothing to check a code against and anyone can present
-- a code for any account — which is precisely the unauthenticated bypass the
-- previous hardcoded-code implementation shipped.
--
-- Only the SHA-256 of the token is stored: the token itself is a bearer
-- credential for the rest of the login, so the table must not be enough to
-- complete someone else's sign-in.
CREATE TABLE IF NOT EXISTS credential.mfa_challenges (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    token_hash VARCHAR(64) NOT NULL UNIQUE,
    identity_id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    attempts INT NOT NULL DEFAULT 0,
    expires_at TIMESTAMP WITH TIME ZONE NOT NULL,
    consumed_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_mfa_challenge_attempts CHECK (attempts >= 0)
);

CREATE INDEX IF NOT EXISTS idx_mfa_challenges_expiry ON credential.mfa_challenges (expires_at);

-- Tenant-wide policy. Lives in tenancy so a tenant admin can require a second
-- factor of everyone in their tenant, which is what the console's "MFA
-- enforcement" control has always claimed to do.
CREATE TABLE IF NOT EXISTS tenancy.tenant_security_policy (
    tenant_id UUID PRIMARY KEY REFERENCES tenancy.tenants(id) ON DELETE CASCADE,
    require_mfa BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by UUID
);
