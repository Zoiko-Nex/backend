-- ZN-INT-IDD-001 §7 and Appendix A — receiving MVNOC Nexus's asynchronous
-- notifications (activation, porting, renewal, usage, port-out validation and
-- deactivation, device swap, roaming, SMS reply, batch completion).
--
-- Nexus signs nothing and sends no auth header (async spec v1.6), and its
-- notifications carry no event id. So:
--   * each connector gets its own callback endpoint, addressed by a URL that
--     embeds a random secret; only the secret's SHA-256 is stored, and the
--     secret is shown once, when the endpoint is created;
--   * MVNOC's source addresses are an allowlist held as data on the endpoint
--     (INT-SEC-017: defence in depth, never the only control);
--   * a redelivery is recognised by a digest of the body. A notification that
--     answers one of our requests (it carries our transaction id or a batch id)
--     is the same notification whenever it arrives again; one that does not
--     (device swap, SMS reply) can legitimately repeat byte for byte, so it is a
--     redelivery only within the endpoint's redelivery window. Port-out
--     validations are never de-duplicated: each is a question we answered.
--
-- Baseline (CLAUDE.md §6) deviations, deliberately:
--   * country_code, jurisdiction_code (both tables): these rows belong to a
--     connector, which carries its jurisdiction;
--   * status (endpoints): an endpoint is active or retired, held as is_active,
--     with one active endpoint per connector enforced by a partial unique index;
--   * id: each table's primary key is named for the entity (callback_endpoint_id,
--     callback_id), as everywhere else in this schema.
--
-- Both tables are Class B and refer to their connector ON DELETE RESTRICT:
-- connectors are retired, never deleted, and deleting one must not silently
-- take the record of what its provider told us with it.

CREATE TABLE IF NOT EXISTS integration.provider_callback_endpoints (
    callback_endpoint_id  UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE RESTRICT,
    token_hash            VARCHAR(64)  NOT NULL,
    -- Source addresses MVNOC sends from. With enforcement on and the list empty,
    -- nothing is accepted: the safe state until MVNOC supplies its addresses.
    allowed_source_cidrs  CIDR[]       NOT NULL DEFAULT '{}',
    enforce_source_allowlist BOOLEAN   NOT NULL DEFAULT TRUE,
    -- What a port-out validation is answered with when ZoikoNex cannot validate
    -- it (no validator, or the validator failed). Never 7A (MDN_OK): approving a
    -- port-out we could not check hands a customer's number to whoever asked.
    -- Compared normalised, so no spelling of 7A gets past it.
    port_out_unavailable_code VARCHAR(10) NOT NULL
                              CHECK (upper(btrim(port_out_unavailable_code)) <> '7A'),
    -- How long an identical notification without a transaction or batch id
    -- counts as a redelivery rather than a new event. MVNOC's retry behaviour is
    -- not documented (ZN-INT-IDD-001 §13), so it is data, editable per endpoint.
    redelivery_window_seconds INT      NOT NULL
                              CHECK (redelivery_window_seconds BETWEEN 1 AND 604800),
    is_active             BOOLEAN      NOT NULL DEFAULT TRUE,
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255) NOT NULL,
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255) NOT NULL,
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255),
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(50)  NOT NULL DEFAULT 'CONSOLE',
    trace_id              VARCHAR(255),
    evidence_id           UUID
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_active_callback_endpoint
    ON integration.provider_callback_endpoints (connector_id)
    WHERE is_active;

COMMENT ON TABLE integration.provider_callback_endpoints IS
    'owner:integration-ecosystem | class:B | ZN-INT-IDD-001 §7 — per-connector endpoint for unsigned provider callbacks: URL secret (hash only), source allowlist, port-out fallback answer, redelivery window.';

CREATE TABLE IF NOT EXISTS integration.provider_callbacks (
    callback_id           UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE RESTRICT,
    callback_endpoint_id  UUID         NOT NULL
                              REFERENCES integration.provider_callback_endpoints(callback_endpoint_id) ON DELETE RESTRICT,
    request_type          VARCHAR(80)  NOT NULL,
    provider_transaction_id VARCHAR(64),
    batch_id              VARCHAR(64),
    payload_digest        VARCHAR(64)  NOT NULL,
    -- The fields this integration knows each notification type to carry, and
    -- nothing else: no SMS text (its digest and length instead), no port-out
    -- account number, password, name or address, no IMSI; an MSISDN or ICCID
    -- only as <field>Hmac (SUBSCRIBER_HASH_KEY) and <field>Last4.
    payload_json          JSONB        NOT NULL,
    result_code           VARCHAR(40),
    result_class          VARCHAR(30),
    -- What the notification says about the request it answers, and whether
    -- that is the last word (a hold awaiting resolution is not).
    outcome               VARCHAR(30)
                              CHECK (outcome IS NULL OR outcome IN
                                     ('SUCCESS','PENDING','PROVIDER_REJECTED','PROVIDER_ERROR','OUTCOME_UNKNOWN')),
    outcome_final         BOOLEAN      NOT NULL DEFAULT FALSE,
    matched_invocation_id UUID,
    -- APPLIED: completed the invocation it answers. UNMATCHED: no invocation
    -- with its transaction id (yet — one written later picks it up).
    -- SUPERSEDED: matched an invocation that already had a final outcome.
    -- RECORDED: informational. UNKNOWN_TYPE: a requestType we do not know.
    -- ANSWERED: a port-out validation we answered.
    status                VARCHAR(20)  NOT NULL
                              CHECK (status IN ('APPLIED','UNMATCHED','SUPERSEDED','RECORDED','UNKNOWN_TYPE','ANSWERED')),
    -- The code ZoikoNex answered a port-out validation with.
    answered_code         VARCHAR(10),
    source_ip             INET,
    received_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    -- Redeliveries are counted on the original, not stored again.
    delivery_count        INT          NOT NULL DEFAULT 1,
    last_delivered_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255) NOT NULL,
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255) NOT NULL,
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255),
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(50)  NOT NULL DEFAULT 'PROVIDER_CALLBACK',
    trace_id              VARCHAR(255),
    evidence_id           UUID
);

-- Redelivery lookup: the newest delivery of a body to a connector.
CREATE INDEX IF NOT EXISTS idx_provider_callbacks_digest
    ON integration.provider_callbacks (connector_id, payload_digest, received_at DESC);

CREATE INDEX IF NOT EXISTS idx_provider_callbacks_connector_time
    ON integration.provider_callbacks (tenant_id, connector_id, received_at DESC);

-- Notifications waiting for the invocation they answer.
CREATE INDEX IF NOT EXISTS idx_provider_callbacks_unmatched
    ON integration.provider_callbacks (tenant_id, connector_id, provider_transaction_id)
    WHERE status = 'UNMATCHED';

COMMENT ON TABLE integration.provider_callbacks IS
    'owner:integration-ecosystem | class:B | data_residency:required | ZN-INT-IDD-001 Appendix A — received provider notifications, persisted before acknowledgement.';

-- A callback completes the invocation it answers: an activation recorded
-- PENDING ("100" INPROGRESS) becomes SUCCESS or a refusal when Nexus reports
-- the outcome. The original outcome is kept; completion is recorded beside it.
-- completion_final is false for a hold (a port awaiting resolution), which a
-- later notification for the same request may still replace.
ALTER TABLE integration.connector_invocations
    ADD COLUMN IF NOT EXISTS completed_outcome VARCHAR(30)
        CHECK (completed_outcome IS NULL OR completed_outcome IN
               ('SUCCESS','PENDING','PROVIDER_REJECTED','PROVIDER_ERROR','OUTCOME_UNKNOWN')),
    ADD COLUMN IF NOT EXISTS completed_result_code VARCHAR(40),
    ADD COLUMN IF NOT EXISTS completion_final BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS completed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS completion_callback_id UUID;

-- A notification finds its invocation by (tenant, connector, transaction id);
-- the existing index is keyed by provider name and does not serve it.
CREATE INDEX IF NOT EXISTS idx_connector_invocations_connector_txn
    ON integration.connector_invocations (tenant_id, connector_id, provider_transaction_id)
    WHERE provider_transaction_id IS NOT NULL;
