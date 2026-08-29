-- Migration 000015: §17.1 inbound webhook gateway
--
-- There was no inbound webhook receiver in this service at all. The only one in
-- the repo lives in payments (delivery/http/webhook.go), which is a core
-- business domain, and it fails the standard in six places at once:
--
--   INT-ARC-001/006  inbound traffic terminates in a business domain rather than
--                    at the edge, and provider-shaped fields (provider_event_id,
--                    provider_payment_id) reach a core handler with no ACL.
--   INT-TEN-001/003  the tenant is read straight out of the request body. There
--                    is no server-side resolver. A code comment says "the
--                    integration-ecosystem connector maps the provider account →
--                    tenant", but no such component was in the path.
--   INT-WHK-002      the signature scheme is our own HMAC over the body, not the
--                    provider's registered scheme, so a real Stripe webhook
--                    cannot be verified by it.
--   INT-WHK-004      the signature covers no timestamp, so a captured webhook
--                    replays forever.
--   INT-WHK-005      dedup is (tenant_id, provider_event_id), not
--                    (connection_id, provider_event_id).
--   INT-LCM-009/010  one global WEBHOOK_SIGNING_SECRET across every provider and
--                    both environments, so a single secret holder can assert any
--                    tenant_id.
--
-- These three tables are what an endpoint needs to be verifiable, resolvable and
-- deduplicable without trusting anything in the payload.

-- ─────────────────────────────────────────────────────────────────────────────
-- Endpoints: one per connection and provider, each with its own secret.
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.inbound_webhook_endpoints (
    endpoint_id           UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id         UUID         NOT NULL REFERENCES integration.integration_connections(connection_id) ON DELETE CASCADE,
    -- The tenant this connection is bound to. Authoritative for
    -- DEDICATED_TENANT (INT-TEN-002); for SHARED_PARTNER_MULTI_TENANT it is the
    -- owning partner scope and the per-record resolver decides (INT-TEN-003).
    tenant_id             UUID         NOT NULL,
    provider_name         VARCHAR(120) NOT NULL,
    -- INT-WHK-002: the provider's registered scheme, verified against the raw
    -- bytes. Not a house scheme every provider is assumed to have adopted.
    signature_scheme      VARCHAR(40)  NOT NULL
                              CHECK (signature_scheme IN ('STRIPE_V1','ZOIKONEX_HMAC_V1')),
    signature_header      VARCHAR(80)  NOT NULL,
    -- AES-256-GCM sealed verification secret, base64. Same sealing as the
    -- outbound subscription secret: HMAC is symmetric, so it must be recoverable.
    -- Key lives outside this database.
    secret_ciphertext     TEXT         NOT NULL,
    secret_hash           VARCHAR(64)  NOT NULL,
    secret_rotated_at     TIMESTAMPTZ,
    -- INT-WHK-004: ±5 minutes unless the provider contract requires otherwise.
    tolerance_seconds     INT          NOT NULL DEFAULT 300 CHECK (tolerance_seconds BETWEEN 30 AND 3600),
    environment           VARCHAR(20)  NOT NULL DEFAULT 'PRODUCTION' CHECK (environment IN ('SANDBOX','PRODUCTION')),
    status                VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','DISABLED')),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE integration.inbound_webhook_endpoints IS
    'owner:integration-ecosystem | class:B | §17.1 — per-connection inbound endpoint. One secret per endpoint (INT-LCM-009/010), never one global secret.';

COMMENT ON COLUMN integration.inbound_webhook_endpoints.secret_ciphertext IS
    'INT-SEC-007: sealed at rest. The plaintext exists only in memory during verification.';

-- One endpoint per connection and environment. A second row for the same pair
-- would mean two secrets could verify the same traffic.
CREATE UNIQUE INDEX IF NOT EXISTS uq_inbound_endpoint_connection_env
    ON integration.inbound_webhook_endpoints (connection_id, environment);

CREATE INDEX IF NOT EXISTS idx_inbound_endpoints_tenant
    ON integration.inbound_webhook_endpoints (tenant_id, status);

-- ─────────────────────────────────────────────────────────────────────────────
-- Tenant routing keys — INT-TEN-003.
--
-- For SHARED_PARTNER_MULTI_TENANT the tenant is selected by a server-side
-- mapping from a trusted routing attribute registered ahead of time: a merchant
-- account, a partner subaccount, a contracted operator code, an mTLS identity.
-- The attribute VALUE may be read from the payload; which tenant it means is
-- decided here and nowhere else. A free-form payload tenant_id is never enough.
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.tenant_routing_keys (
    route_id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id         UUID         NOT NULL REFERENCES integration.integration_connections(connection_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    routing_attribute     VARCHAR(80)  NOT NULL,
    routing_value         VARCHAR(255) NOT NULL,
    is_active             BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE integration.tenant_routing_keys IS
    'owner:integration-ecosystem | class:B | INT-TEN-003 — server-side tenant resolver for shared partner connections.';

-- The uniqueness is what makes resolution deterministic: one routing value
-- cannot map to two tenants, so INT-TEN-004 ambiguity is impossible by
-- construction rather than by a check the code has to remember to make.
CREATE UNIQUE INDEX IF NOT EXISTS uq_routing_key_value
    ON integration.tenant_routing_keys (connection_id, routing_attribute, routing_value)
    WHERE is_active;

-- ─────────────────────────────────────────────────────────────────────────────
-- Received events — INT-WHK-005 dedup and INT-WHK-007 durable receipt.
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.inbound_webhook_events (
    inbound_event_id      UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    endpoint_id           UUID         NOT NULL REFERENCES integration.inbound_webhook_endpoints(endpoint_id) ON DELETE CASCADE,
    connection_id         UUID         NOT NULL,
    tenant_id             UUID         NOT NULL,
    provider_name         VARCHAR(120) NOT NULL,
    provider_event_id     VARCHAR(255) NOT NULL,
    provider_event_type   VARCHAR(255) NOT NULL,
    -- The verified bytes, kept as received. Canonical mapping happens downstream
    -- in the adapter (INT-ARC-009); nothing provider-shaped leaves this table.
    payload_json          JSONB        NOT NULL,
    received_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    processed_at          TIMESTAMPTZ,
    status                VARCHAR(30)  NOT NULL DEFAULT 'RECEIVED'
                              CHECK (status IN ('RECEIVED','PUBLISHED','FAILED')),
    correlation_id        VARCHAR(255)
);

COMMENT ON TABLE integration.inbound_webhook_events IS
    'owner:integration-ecosystem | class:B | data_residency:required | §17.1 verified receipt, persisted before acknowledgement (INT-WHK-007).';

-- INT-WHK-005: dedup on (connection_id, provider_event_id), not on tenant. The
-- provider guarantees its event id is unique within its own account, which is
-- what the connection represents — a tenant-scoped key would let the same
-- provider event be accepted twice under two tenants on a shared connection.
CREATE UNIQUE INDEX IF NOT EXISTS uq_inbound_event_dedup
    ON integration.inbound_webhook_events (connection_id, provider_event_id);

CREATE INDEX IF NOT EXISTS idx_inbound_events_tenant
    ON integration.inbound_webhook_events (tenant_id, received_at DESC);

CREATE INDEX IF NOT EXISTS idx_inbound_events_status
    ON integration.inbound_webhook_events (status, received_at)
    WHERE status <> 'PUBLISHED';

-- ─────────────────────────────────────────────────────────────────────────────
-- Quarantine can now hold a record with no tenant.
--
-- INT-TEN-004 says an unmapped or ambiguous tenant resolution goes to
-- quarantine. quarantine_records.tenant_id was NOT NULL, so the one case the
-- reason code TENANT_AMBIGUITY exists for could not be written — the writer
-- would have had to invent a tenant to record that it could not determine one.
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE integration.quarantine_records
    ALTER COLUMN tenant_id DROP NOT NULL;

COMMENT ON COLUMN integration.quarantine_records.tenant_id IS
    'NULL when resolution failed. INT-TEN-004: there is no default tenant, so an unresolvable record is recorded without one rather than under a guess.';
