-- Integration Ecosystem — Connector Capability Matrix + Invocation Ledger
-- Service: integration-ecosystem | Domain 18
--
-- Until now integration.connectors was a catalogue of providers that was never
-- dialled: it recorded base_url/auth_type/vault_credential_path but no code
-- resolved a credential or made an outbound call. These two tables make a
-- connector *callable* while keeping the call surface closed by default.
--
-- connector_operations is the Partner Capability Matrix (v2.2 §4.18 service #2).
-- It is deliberately an ALLOW-LIST: a caller names an operation ("calculate_tax"),
-- never a URL or HTTP verb. Without a registered operation row there is nothing
-- to invoke, so the invocation endpoint can never be turned into an open proxy
-- to arbitrary hosts or arbitrary provider paths.
--
-- connector_invocations is the per-call ledger. Every outbound attempt lands
-- here with its correlation id, latency, attempt count and outcome, so support
-- can answer "did we call the provider, when, and what did it say" without
-- reading application logs. Request/response bodies are NOT stored — they
-- routinely carry PII and card-adjacent data (P0-7, P1-14); only sizes, status
-- and a truncated error string are kept.

CREATE TABLE IF NOT EXISTS integration.connector_operations (
    operation_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    -- Stable name the caller uses. Provider-neutral by convention
    -- ("calculate_tax", not "suretax_soap_v3_request") so the operation survives
    -- swapping the provider underneath it.
    operation_name        VARCHAR(120) NOT NULL,
    http_method           VARCHAR(10)  NOT NULL
                              CHECK (http_method IN ('GET','POST','PUT','PATCH','DELETE')),
    -- Path appended to the connector's base_url. May contain {placeholders},
    -- substituted from the caller's path_params. Must start with '/' and must
    -- not contain '..' — enforced in the domain layer, see ValidatePathTemplate.
    path_template         VARCHAR(500) NOT NULL,
    -- Static headers merged into every call (never credentials — those are
    -- resolved from the connector's vault path at call time).
    static_headers         JSONB,
    -- Per-operation override of the connector default; NULL = inherit.
    timeout_ms             INT,
    -- Whether a failed attempt may be retried. Non-idempotent provider
    -- operations (charge a card, activate a SIM) must set this false, otherwise
    -- a retry after an ambiguous timeout can double-charge.
    is_retryable           BOOLEAN      NOT NULL DEFAULT FALSE,
    -- Sandbox certification gate (v2.2 §11). An operation may only be invoked
    -- against production credentials once certified.
    certification_status   VARCHAR(30)  NOT NULL DEFAULT 'UNCERTIFIED'
                              CHECK (certification_status IN ('UNCERTIFIED','SANDBOX_PASSED','CERTIFIED','REVOKED')),
    certified_at           TIMESTAMPTZ,
    certified_by           VARCHAR(255),
    description            TEXT,
    correlation_id         VARCHAR(255),
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version                INT          NOT NULL DEFAULT 1,
    -- One definition per operation name per connector.
    CONSTRAINT uq_connector_operation UNIQUE (connector_id, operation_name)
);

COMMENT ON TABLE integration.connector_operations IS
    'owner:integration-ecosystem | class:B | data_residency:required';
COMMENT ON COLUMN integration.connector_operations.path_template IS
    'Allow-list entry. Callers name an operation, never a URL — this is what stops the invoke endpoint becoming an open proxy.';

CREATE INDEX IF NOT EXISTS idx_connector_operations_tenant
    ON integration.connector_operations (tenant_id, connector_id);

CREATE TABLE IF NOT EXISTS integration.connector_invocations (
    invocation_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connector_id          UUID         NOT NULL,
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    operation_name        VARCHAR(120) NOT NULL,
    provider_name         VARCHAR(100) NOT NULL,
    http_method           VARCHAR(10)  NOT NULL,
    -- Resolved target, credentials stripped. Kept for support triage.
    request_url           VARCHAR(1000) NOT NULL,
    request_bytes         INT          NOT NULL DEFAULT 0,
    response_status       INT,
    response_bytes        INT          NOT NULL DEFAULT 0,
    attempts              INT          NOT NULL DEFAULT 1,
    duration_ms           INT          NOT NULL DEFAULT 0,
    outcome               VARCHAR(30)  NOT NULL
                              CHECK (outcome IN ('SUCCESS','PROVIDER_ERROR','TIMEOUT','TRANSPORT_ERROR','RATE_LIMITED','REJECTED')),
    -- Truncated provider error text. Never a full response body.
    error_summary         VARCHAR(500),
    -- Set when the failure was handed to the DLQ for replay.
    dlq_id                UUID,
    idempotency_key       VARCHAR(255),
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE integration.connector_invocations IS
    'owner:integration-ecosystem | class:B | data_residency:required';
COMMENT ON COLUMN integration.connector_invocations.request_bytes IS
    'Size only. Bodies are never persisted here — they carry PII and card-adjacent data (P0-7).';

CREATE INDEX IF NOT EXISTS idx_connector_invocations_tenant_time
    ON integration.connector_invocations (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_connector_invocations_connector
    ON integration.connector_invocations (connector_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_connector_invocations_correlation
    ON integration.connector_invocations (correlation_id);
