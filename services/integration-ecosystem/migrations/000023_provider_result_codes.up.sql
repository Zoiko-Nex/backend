-- ZN-INT-IDD-001 §8 — the provider result-code registry, and the invocation
-- ledger columns that let a 2xx carrying a failure be recorded as one.
--
-- Why a table and not a Go map: a provider's taxonomy changes on the provider's
-- schedule (MVNOC sent the T-Mobile GENS table on 2026-10-21 and it will be
-- revised), and what each code means operationally is a decision an operator
-- must be able to review and correct without a deploy. Code decides *how* an
-- outcome class is treated; this table decides *which* class a code is.
--
-- Scoped per connector: a connector certifies against a specific taxonomy
-- version, and two connectors to the same provider may legitimately be on
-- different versions during a rollout.
--
-- Baseline (CLAUDE.md §6) deviations, deliberately:
--   country_code, jurisdiction_code — a result code is the provider's vocabulary,
--     not a jurisdictional fact; jurisdiction is a property of the connector the
--     row hangs off, and copying it here would let the two disagree.
--   status — is_active is the single authority for whether a row classifies.
--     Rows are never hard-deleted (class B); retiring one sets is_active = FALSE
--     with deleted_at/deleted_by.

CREATE TABLE IF NOT EXISTS integration.provider_result_codes (
    result_code_id        UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE CASCADE,

    -- The provider's code exactly as it appears on the wire: '100', '105',
    -- 'GENS-0013', '8A', 'MPE0102E'.
    code                  VARCHAR(40)  NOT NULL,
    -- Some providers reuse one code for different outcomes and distinguish them
    -- only by message (T-Mobile GENS-0322 is an error for "Product cannot be
    -- added" and a warning for "SLO is auto added for …"). When set, the row
    -- applies only if the provider message contains this text (case-insensitive).
    -- NULL is the code's default row.
    message_match         VARCHAR(200),
    -- Free text grouping for the console: NEXUS, CARRIER, PORT, PORT_OUT_RESPONSE.
    code_family           VARCHAR(40)  NOT NULL,

    severity              VARCHAR(10)  NOT NULL
                              CHECK (severity IN ('INFO','WARNING','ERROR')),
    -- The platform's decision about the code. These classes are behaviour and are
    -- therefore fixed here; which class a code belongs to is data.
    outcome_class         VARCHAR(30)  NOT NULL
                              CHECK (outcome_class IN (
                                  'SUCCESS',              -- effect applied
                                  'PENDING',              -- accepted, not yet applied; a callback or status query completes it
                                  'BUSINESS_REJECTION',   -- understood and refused; fix the request, never auto-retry
                                  'NOT_FOUND',            -- referenced subscriber/SIM/device does not exist
                                  'IN_PROGRESS_CONFLICT', -- refused because another transaction for the subscriber is in flight; not applied
                                  'RATE_LIMITED',         -- refused by provider quota; not applied
                                  'TRANSIENT',            -- provider-side temporary; a write may or may not have applied
                                  'PROVIDER_FAULT'        -- provider internal failure needing manual intervention
                              )),
    -- The provider's own "retriable" column, kept verbatim. For T-Mobile it means
    -- "correct the request and resubmit", NOT "safe to repeat unchanged", so it
    -- never drives automatic retry. NULL = the provider did not say.
    provider_resubmittable BOOLEAN,
    -- The provider tells partners to raise a ticket for this code.
    requires_escalation   BOOLEAN      NOT NULL DEFAULT FALSE,

    message               TEXT         NOT NULL,
    reason                TEXT,
    action_to_fix         TEXT,

    -- Provenance: which provider document this row came from.
    source_document       VARCHAR(200) NOT NULL,
    source_version        VARCHAR(50),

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
    -- Where the row came from: 'IMPORT' via the registry API.
    source_system         VARCHAR(50)  NOT NULL DEFAULT 'IMPORT',
    trace_id              VARCHAR(255),
    evidence_id           UUID
);

-- One default row per code, and one row per (code, message_match).
CREATE UNIQUE INDEX IF NOT EXISTS uq_provider_result_code
    ON integration.provider_result_codes (connector_id, code, COALESCE(message_match, ''));

CREATE INDEX IF NOT EXISTS idx_provider_result_codes_tenant_connector
    ON integration.provider_result_codes (tenant_id, connector_id)
    WHERE is_active;

COMMENT ON TABLE integration.provider_result_codes IS
    'owner:integration-ecosystem | class:B | ZN-INT-IDD-001 §8 — per-connector provider result-code taxonomy. Data, not code: imported from provider documents and reviewable without a deploy.';

-- ─── Invocation ledger ───────────────────────────────────────────────────────
--
-- Until now any 2xx was recorded as SUCCESS. Nexus answers business failures
-- with HTTP 200 and a result code, so a refused activation was being logged as
-- a successful one. The new outcomes record what the provider actually said.

ALTER TABLE integration.connector_invocations
    DROP CONSTRAINT IF EXISTS connector_invocations_outcome_check;

-- NOT VALID, then VALIDATE: adding a checked constraint directly scans the whole
-- ledger under an ACCESS EXCLUSIVE lock, blocking every invocation for the
-- duration. VALIDATE takes a lock that lets writes continue.
ALTER TABLE integration.connector_invocations
    ADD CONSTRAINT connector_invocations_outcome_check
    CHECK (outcome IN (
        'SUCCESS','PROVIDER_ERROR','TIMEOUT','TRANSPORT_ERROR','RATE_LIMITED','REJECTED',
        'PENDING',            -- provider accepted; completion arrives by callback or status query
        'PROVIDER_REJECTED',  -- provider answered with a business refusal (often HTTP 200)
        'OUTCOME_UNKNOWN'     -- a write whose effect cannot be determined; query provider state before acting
    )) NOT VALID;

ALTER TABLE integration.connector_invocations
    VALIDATE CONSTRAINT connector_invocations_outcome_check;

ALTER TABLE integration.connector_invocations
    ADD COLUMN IF NOT EXISTS provider_result_code    VARCHAR(40),
    ADD COLUMN IF NOT EXISTS provider_result_class   VARCHAR(30),
    -- Warning codes the provider attached to an otherwise successful answer.
    ADD COLUMN IF NOT EXISTS provider_warning_codes  TEXT[],
    -- The per-request id we sent the provider (Nexus partnerTransactionId). Unique
    -- per request, and the key an asynchronous callback is matched back on.
    ADD COLUMN IF NOT EXISTS provider_transaction_id VARCHAR(64);

CREATE INDEX IF NOT EXISTS idx_connector_invocations_provider_txn
    ON integration.connector_invocations (provider_name, provider_transaction_id)
    WHERE provider_transaction_id IS NOT NULL;
