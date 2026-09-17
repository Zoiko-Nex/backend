DROP TABLE IF EXISTS tenancy.tenant_security_policy;
DROP TABLE IF EXISTS credential.mfa_challenges;
DROP TABLE IF EXISTS credential.mfa_recovery_codes;

ALTER TABLE credential.authenticators
    DROP COLUMN IF EXISTS mfa_enrolled_at,
    DROP COLUMN IF EXISTS mfa_pending_started_at,
    DROP COLUMN IF EXISTS mfa_pending_secret;
