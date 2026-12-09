-- Integration Ecosystem — callbacks refused at the source allowlist (#79, ZN-INT-IDD-001 §7)
--
-- A callback that carries the endpoint's URL secret but comes from an address
-- not on the endpoint's allowlist was only logged. Until MVNOC supplies the
-- addresses it sends from, that is every Nexus callback: every activation and
-- port result is refused, every async write stays PENDING, and nothing but a
-- log line says why.
--
-- The secret is checked first, so a row here means the sender knew the secret:
-- MVNOC sending from an address we have not allowlisted, or a leaked secret.
-- Both need a human. A wrong secret (probing) is still only logged: recording
-- those would let anyone on the internet grow this table.
--
-- One row per endpoint and source address, counted, so a sender retrying all
-- day is one row. The body is never stored: an unauthenticated body is not
-- evidence of anything, and may carry subscriber data.
--
-- The addresses listed here are NOT an allowlist to copy. An address is added
-- only once MVNOC confirms it (ZN-INT-IDD-001 §13 item 13).
--
-- Baseline (CLAUDE.md §6) deviations, as for provider_callbacks (000025):
-- country_code / jurisdiction_code come from the connector; the primary key
-- is named for the entity; created_* / updated_* are first / last seen, set by
-- the receiver (source_system 'PROVIDER_CALLBACK').

CREATE TABLE IF NOT EXISTS integration.provider_callback_refusals (
    refusal_id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE RESTRICT,
    callback_endpoint_id  UUID         NOT NULL
                              REFERENCES integration.provider_callback_endpoints(callback_endpoint_id) ON DELETE RESTRICT,
    -- The address the request is attributed to (TCP peer, or X-Forwarded-For
    -- only behind our trusted proxies). 'unknown' when it could not be parsed.
    source_address        VARCHAR(64)  NOT NULL,
    reason                VARCHAR(40)  NOT NULL
                              CHECK (reason IN ('SOURCE_NOT_ALLOWED')),
    refusal_count         BIGINT       NOT NULL DEFAULT 1 CHECK (refusal_count > 0),
    first_seen_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    last_seen_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    status                VARCHAR(20)  NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN')),
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255) NOT NULL DEFAULT 'provider-callback',
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255) NOT NULL DEFAULT 'provider-callback',
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255),
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(50)  NOT NULL DEFAULT 'PROVIDER_CALLBACK',
    trace_id              VARCHAR(255),
    evidence_id           UUID,
    CONSTRAINT uq_callback_refusal UNIQUE (callback_endpoint_id, source_address, reason)
);

-- The alert runner reads refusals seen in a window, across tenants.
CREATE INDEX IF NOT EXISTS idx_callback_refusals_last_seen
    ON integration.provider_callback_refusals (last_seen_at);

CREATE INDEX IF NOT EXISTS idx_callback_refusals_connector
    ON integration.provider_callback_refusals (tenant_id, connector_id, last_seen_at DESC);

COMMENT ON TABLE integration.provider_callback_refusals IS
    'owner:integration-ecosystem | class:B | data_residency:required | ZN-INT-IDD-001 §7 — callbacks that presented the endpoint secret from an address not on its allowlist; one counted row per endpoint and source. Not an allowlist.';
