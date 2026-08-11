-- Integration Ecosystem — Connector credential metadata
-- Service: integration-ecosystem | Domain 18
--
-- ED-2026-08 §4.4 requires credential entry through "authenticated, authorized,
-- audited tenant or controlled operations APIs — never email, ticket comments,
-- chat, source code, or plaintext configuration". Until now this service could
-- only record a vault path that somebody had populated out of band, so a tenant
-- had no lawful way to supply a credential at all.
--
-- This table holds METADATA ONLY. §4.4: "No secret value is readable through
-- APIs, logs, support tooling, analytics, or evidence records after initial
-- submission; only metadata such as provider, credential type, fingerprint/key
-- ID, created_at, expiry, last_used_at, and status may be exposed."
--
-- The secret itself goes to Vault under the v3.0 secrets architecture. This
-- migration deliberately creates no column capable of holding one — not even an
-- encrypted one — because §4.4 also forbids inventing a competing key hierarchy.

CREATE TABLE IF NOT EXISTS integration.connector_credentials (
    credential_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    -- Which environment this credential is for. A production credential is never
    -- available on a developer workstation (§4.4), so the two are separate rows
    -- with separate vault paths.
    environment           VARCHAR(20)  NOT NULL DEFAULT 'PRODUCTION'
                              CHECK (environment IN ('SANDBOX','PRODUCTION')),

    -- Mirrors connectors.auth_type; recorded per credential because a connector
    -- may rotate from one form to another.
    credential_type       VARCHAR(40)  NOT NULL
                              CHECK (credential_type IN ('OAUTH2_CLIENT_CREDENTIALS','API_KEY','MTLS','HMAC')),

    -- Where the secret actually lives. Derived by the service, not supplied by
    -- the caller, so a tenant cannot point a connector at another tenant's path.
    vault_path            VARCHAR(500) NOT NULL,

    -- Non-reversible identifier so operators can confirm WHICH credential is
    -- installed without being able to reconstruct it. sha256 of the material,
    -- truncated: enough to compare, useless as a forgery input.
    fingerprint           VARCHAR(64)  NOT NULL,
    -- Last four characters of the key, the convention every provider console
    -- uses so a human can match it against the provider's own UI.
    hint_suffix           VARCHAR(8),

    status                VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE'
                              CHECK (status IN ('ACTIVE','ROTATED','REVOKED','COMPROMISED')),
    -- §13.3 presumes compromise on credible suspicion; the state is recorded so
    -- the incident and its closure are evidenced rather than implicit.
    compromised_at        TIMESTAMPTZ,
    compromise_note       VARCHAR(500),

    expires_at            TIMESTAMPTZ,
    last_used_at          TIMESTAMPTZ,
    rotated_at            TIMESTAMPTZ,
    -- The credential this one replaced, so a rotation chain is auditable.
    replaces_credential_id UUID,

    submitted_by          VARCHAR(255) NOT NULL,
    revoked_by            VARCHAR(255),
    evidence_ref          VARCHAR(255),
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version               INT          NOT NULL DEFAULT 1
);

COMMENT ON TABLE integration.connector_credentials IS
    'owner:integration-ecosystem | class:B | data_residency:required — ED-2026-08 §4.4 credential METADATA only. No column here can hold a secret, by design.';
COMMENT ON COLUMN integration.connector_credentials.vault_path IS
    'Derived by the service from tenant + connector + environment. Never accepted from the caller.';
COMMENT ON COLUMN integration.connector_credentials.fingerprint IS
    'sha256 of the submitted material. Comparison only — never a forgery input, never returned in full to a tenant.';

-- One ACTIVE credential per connector per environment. A rotation marks the old
-- row ROTATED in the same transaction, so this partial unique index is what
-- prevents two live credentials silently competing.
CREATE UNIQUE INDEX IF NOT EXISTS uq_active_credential_per_env
    ON integration.connector_credentials (connector_id, environment)
    WHERE status = 'ACTIVE';

CREATE INDEX IF NOT EXISTS idx_connector_credentials_tenant
    ON integration.connector_credentials (tenant_id, connector_id, status);
CREATE INDEX IF NOT EXISTS idx_connector_credentials_expiry
    ON integration.connector_credentials (expires_at)
    WHERE status = 'ACTIVE' AND expires_at IS NOT NULL;
