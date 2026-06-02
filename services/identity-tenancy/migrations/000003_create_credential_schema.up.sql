CREATE SCHEMA IF NOT EXISTS credential;

CREATE TABLE IF NOT EXISTS credential.authenticators (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    identity_id UUID NOT NULL, -- Logical link to identity.users
    password_hash VARCHAR(255) NOT NULL,
    mfa_secret VARCHAR(255),
    failure_count INT NOT NULL DEFAULT 0,
    locked_until TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_failure_count CHECK (failure_count >= 0)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_credentials_identity ON credential.authenticators (identity_id);

CREATE TABLE IF NOT EXISTS credential.password_history (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    authenticator_id UUID NOT NULL REFERENCES credential.authenticators(id) ON DELETE CASCADE,
    password_hash VARCHAR(255) NOT NULL,
    set_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_pw_history_auth ON credential.password_history (authenticator_id, set_at DESC);

CREATE TABLE IF NOT EXISTS credential.webauthn_credentials (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    authenticator_id UUID NOT NULL REFERENCES credential.authenticators(id) ON DELETE CASCADE,
    key_id VARCHAR(255) NOT NULL,
    public_key VARCHAR(512) NOT NULL,
    counter INT NOT NULL DEFAULT 0,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);
