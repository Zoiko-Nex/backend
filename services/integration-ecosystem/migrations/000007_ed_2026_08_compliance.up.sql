-- Integration Ecosystem — ED-2026-08 compliance
-- Service: integration-ecosystem | Domain 18
--
-- EXPAND phase only (ED-2026-08 §12.1). Every change is additive: new tables,
-- new nullable/defaulted columns, and CHECK constraints that are WIDENED rather
-- than narrowed. Code running before this migration continues to operate, and
-- code running after it does not require a backfill to function. No CONTRACT
-- step is included here — removals happen in a later controlled release.
--
-- Brings the outbound webhook subsystem and the connector registry up to:
--   §4.1  provider tenancy + separately governed commercial/regulatory topology
--   §7.2  DeliveryAttempt minimum record
--   §8.1  24-hour recovery entitlement (deadline, not a fixed attempt budget)
--   §8.3  outcome taxonomy incl. consecutive-410 endpoint retirement
--   §8.4  replay retention and erasure-aware replay refusal
--   §9.2  versioned signing keys with overlapping rotation validity
--   §10   maker–checker activation, maker ≠ checker

-- ─────────────────────────────────────────────────────────────────────────────
-- §4.1 — Provider tenancy and commercial / regulatory topology
--
-- tenancy_mode is carried as DATA, never as hard-coded branching. Crucially it
-- is NOT a proxy for legal entity, funds flow, merchant status, processing role
-- or revenue presentation (AC-11) — each of those is its own governed,
-- versioned attribute, so a connection cannot acquire a regulatory posture by
-- configuration accident.
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE integration.connectors
    ADD COLUMN IF NOT EXISTS tenancy_mode VARCHAR(30),
    ADD COLUMN IF NOT EXISTS contracting_entity VARCHAR(255),
    ADD COLUMN IF NOT EXISTS credential_scope VARCHAR(30),
    ADD COLUMN IF NOT EXISTS funds_flow_mode VARCHAR(50),
    ADD COLUMN IF NOT EXISTS merchant_or_payee_role VARCHAR(30),
    ADD COLUMN IF NOT EXISTS regulated_role VARCHAR(120),
    ADD COLUMN IF NOT EXISTS data_processing_role VARCHAR(40),
    ADD COLUMN IF NOT EXISTS revenue_presentation VARCHAR(20),
    ADD COLUMN IF NOT EXISTS arrangement_version VARCHAR(120);

-- Nullable on purpose: existing connectors pre-date the directive and must not
-- be invalidated by an EXPAND migration. The API refuses to ACTIVATE a
-- connection whose topology is incomplete, which is where the gate belongs.
ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS chk_connector_tenancy_mode;
ALTER TABLE integration.connectors
    ADD CONSTRAINT chk_connector_tenancy_mode CHECK (
        tenancy_mode IS NULL OR
        tenancy_mode IN ('ZOIKO_MANAGED','TENANT_MANAGED','PROVIDER_SUBACCOUNT')
    );

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS chk_connector_revenue_presentation;
ALTER TABLE integration.connectors
    ADD CONSTRAINT chk_connector_revenue_presentation CHECK (
        revenue_presentation IS NULL OR
        revenue_presentation IN ('GROSS','NET','N-A','UNDER_REVIEW')
    );

COMMENT ON COLUMN integration.connectors.tenancy_mode IS
    'ED-2026-08 §4.1. Data, not branching. NOT a proxy for legal entity, funds flow, merchant status, processing role or revenue presentation (AC-11).';
COMMENT ON COLUMN integration.connectors.regulated_role IS
    'ED-2026-08 §4.1. Approved Legal/Compliance classification — never inferred from tenancy_mode.';
COMMENT ON COLUMN integration.connectors.revenue_presentation IS
    'ED-2026-08 §4.3. UNDER_REVIEW is fail-closed for any launch arrangement Zoiko intends to resell or margin.';

CREATE INDEX IF NOT EXISTS idx_connectors_tenancy_mode
    ON integration.connectors (tenant_id, tenancy_mode);

-- ─────────────────────────────────────────────────────────────────────────────
-- §10 — Maker–checker production activation
--
-- "No production supplier connection may be activated by an unrestricted button
-- press." The hard rule is that the identity which creates or materially changes
-- a connection cannot be its final checker, and RBAC must enforce it
-- technically — hence maker_identity is stored, and the DB itself refuses a
-- self-approved activation.
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.connector_activations (
    activation_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connector_id          UUID         NOT NULL
                              REFERENCES integration.connectors(connector_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    environment           VARCHAR(20)  NOT NULL DEFAULT 'PRODUCTION'
                              CHECK (environment IN ('SANDBOX','PRODUCTION')),
    -- Stage 1
    maker_identity        VARCHAR(255) NOT NULL,
    maker_at              TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    adapter_version       VARCHAR(120),
    -- Stage 2: automated qualification
    qualification_status  VARCHAR(20)  NOT NULL DEFAULT 'PENDING'
                              CHECK (qualification_status IN ('PENDING','PASSED','FAILED')),
    qualification_suite   VARCHAR(120),
    qualification_digest  VARCHAR(128),
    qualification_at      TIMESTAMPTZ,
    -- Stages 3-5: recorded as approval rows below; this is the roll-up
    approvals_complete    BOOLEAN      NOT NULL DEFAULT FALSE,
    -- Stage 6
    checker_identity      VARCHAR(255),
    checked_at            TIMESTAMPTZ,
    state                 VARCHAR(30)  NOT NULL DEFAULT 'DRAFT'
                              CHECK (state IN ('DRAFT','QUALIFIED','APPROVED','ACTIVATED','REJECTED','WITHDRAWN')),
    reject_reason         VARCHAR(500),
    evidence_ref          VARCHAR(255),
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version               INT          NOT NULL DEFAULT 1,
    -- Defence in depth behind RBAC: even a bug in the service cannot record a
    -- self-approved activation.
    CONSTRAINT chk_maker_is_not_checker CHECK (
        checker_identity IS NULL OR LOWER(checker_identity) <> LOWER(maker_identity)
    )
);

COMMENT ON TABLE integration.connector_activations IS
    'owner:integration-ecosystem | class:B | data_residency:required — ED-2026-08 §10 maker-checker record';
COMMENT ON CONSTRAINT chk_maker_is_not_checker ON integration.connector_activations IS
    'ED-2026-08 §10 hard rule: the identity that creates or materially changes a production connection cannot be its final checker.';

CREATE INDEX IF NOT EXISTS idx_connector_activations_connector
    ON integration.connector_activations (connector_id, created_at DESC);

CREATE TABLE IF NOT EXISTS integration.connector_activation_approvals (
    approval_id           UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    activation_id         UUID         NOT NULL
                              REFERENCES integration.connector_activations(activation_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    -- Stage 3 OPERATIONAL, stage 4 BUSINESS, stage 5 conditional domain roles.
    approval_role         VARCHAR(40)  NOT NULL
                              CHECK (approval_role IN ('OPERATIONAL','BUSINESS','SECURITY','PRIVACY','FINANCE','LEGAL','COMPLIANCE')),
    approver_identity     VARCHAR(255) NOT NULL,
    decision              VARCHAR(20)  NOT NULL CHECK (decision IN ('APPROVED','REJECTED')),
    note                  VARCHAR(1000),
    evidence_ref          VARCHAR(255),
    decided_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_activation_role UNIQUE (activation_id, approval_role)
);

COMMENT ON TABLE integration.connector_activation_approvals IS
    'owner:integration-ecosystem | class:B | data_residency:required — ED-2026-08 §10 stages 3-5';

CREATE INDEX IF NOT EXISTS idx_activation_approvals_activation
    ON integration.connector_activation_approvals (activation_id);

-- ─────────────────────────────────────────────────────────────────────────────
-- §9.2 — Versioned signing keys with overlapping rotation validity
--
-- The previous implementation invalidated the old secret instantly, forcing a
-- tenant to swap it in a single deploy. §9.2 requires overlapping validity so
-- tenants migrate without verification downtime.
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE integration.webhook_subscriptions
    ADD COLUMN IF NOT EXISTS signing_key_id VARCHAR(40) NOT NULL DEFAULT 'v1',
    ADD COLUMN IF NOT EXISTS prev_secret_hash VARCHAR(64),
    ADD COLUMN IF NOT EXISTS prev_secret_ciphertext TEXT,
    ADD COLUMN IF NOT EXISTS prev_signing_key_id VARCHAR(40),
    ADD COLUMN IF NOT EXISTS prev_secret_expires_at TIMESTAMPTZ,
    -- §7.2 endpoint_version: the DeliveryAttempt must record which endpoint
    -- configuration it was made against, so a later config change does not
    -- silently rewrite history.
    ADD COLUMN IF NOT EXISTS endpoint_version INT NOT NULL DEFAULT 1,
    -- §8.3 consecutive 410s; endpoint is suspended at three.
    ADD COLUMN IF NOT EXISTS consecutive_410 INT NOT NULL DEFAULT 0,
    -- §8.4 retention, defaulted to 30 days but overridable downward by the
    -- controlling retention class, tenant policy or jurisdiction.
    ADD COLUMN IF NOT EXISTS replay_retention_days INT NOT NULL DEFAULT 30,
    ADD COLUMN IF NOT EXISTS suspended_reason VARCHAR(500);

COMMENT ON COLUMN integration.webhook_subscriptions.prev_secret_expires_at IS
    'ED-2026-08 §9.2 overlapping rotation window. Both signatures verify until this instant.';
COMMENT ON COLUMN integration.webhook_subscriptions.replay_retention_days IS
    'ED-2026-08 §8.4. 30-day default is a ceiling, not authority to retain personal data unlawfully.';

-- ─────────────────────────────────────────────────────────────────────────────
-- §8.1 / §8.4 — Recovery entitlement and retention on the delivery
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE integration.webhook_deliveries
    -- The 24-hour entitlement is expressed as a deadline, not an attempt count.
    -- An attempt ceiling remains only as churn protection and must not shorten
    -- the entitlement (§8.1).
    ADD COLUMN IF NOT EXISTS first_failed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS deadline_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS outcome_class VARCHAR(20),
    ADD COLUMN IF NOT EXISTS parked_reason VARCHAR(500),
    ADD COLUMN IF NOT EXISTS final_attempt_made BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS consecutive_410 INT NOT NULL DEFAULT 0,
    -- §8.4: set when the canonical payload has been erased. Replay is then
    -- refused with PAYLOAD_UNAVAILABLE_ERASURE rather than sending an empty
    -- business event.
    ADD COLUMN IF NOT EXISTS payload_erased BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS payload_erased_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS retention_expires_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS endpoint_version INT NOT NULL DEFAULT 1;

-- Widen the status vocabulary: PARKED (§8.3) and SUSPENDED are new terminal-ish
-- states. Widening a CHECK is backward compatible — old code writes a subset.
ALTER TABLE integration.webhook_deliveries
    DROP CONSTRAINT IF EXISTS webhook_deliveries_status_check;
ALTER TABLE integration.webhook_deliveries
    ADD CONSTRAINT webhook_deliveries_status_check CHECK (
        status IN ('PENDING','IN_FLIGHT','DELIVERED','FAILED','DEAD_LETTERED','PARKED','SUSPENDED')
    );

ALTER TABLE integration.webhook_deliveries
    DROP CONSTRAINT IF EXISTS chk_delivery_outcome_class;
ALTER TABLE integration.webhook_deliveries
    ADD CONSTRAINT chk_delivery_outcome_class CHECK (
        outcome_class IS NULL OR
        outcome_class IN ('SUCCESS','TRANSIENT','CONFIGURATION','CONTRACT','TERMINAL','SECURITY','PARKED')
    );

COMMENT ON COLUMN integration.webhook_deliveries.deadline_at IS
    'ED-2026-08 §8.1: first_failed_at + 24h. An attempt ceiling must never shorten this entitlement.';

-- The dispatcher claims on (due, not terminal). PARKED/SUSPENDED are excluded so
-- a parked delivery is not repeatedly picked up.
DROP INDEX IF EXISTS integration.idx_webhook_deliveries_due;
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_due
    ON integration.webhook_deliveries (next_attempt_at)
    WHERE status IN ('PENDING','FAILED');

CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_retention
    ON integration.webhook_deliveries (retention_expires_at)
    WHERE payload_erased = FALSE;

-- ─────────────────────────────────────────────────────────────────────────────
-- §7.2 — DeliveryAttempt minimum record
--
-- One row per attempt, separate from the delivery. The directive is explicit
-- (DEF-02, §7.1): delivery_attempt, HTTP response, endpoint, latency, transport
-- signature and transport timestamp are NOT canonical event fields. Keeping them
-- in their own table is what structurally prevents the envelope fork.
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.webhook_delivery_attempts (
    attempt_id            UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    delivery_id           UUID          NOT NULL
                              REFERENCES integration.webhook_deliveries(delivery_id) ON DELETE CASCADE,
    event_id              VARCHAR(255)  NOT NULL,
    tenant_id             UUID          NOT NULL,
    subscription_id       UUID          NOT NULL,
    endpoint_version      INT           NOT NULL DEFAULT 1,
    attempt_no            INT           NOT NULL,
    scheduled_at          TIMESTAMPTZ   NOT NULL,
    started_at            TIMESTAMPTZ,
    completed_at          TIMESTAMPTZ,
    outcome_class         VARCHAR(20)   NOT NULL
                              CHECK (outcome_class IN ('SUCCESS','TRANSIENT','CONFIGURATION','CONTRACT','TERMINAL','SECURITY','PARKED')),
    http_status           INT,
    latency_ms            INT,
    -- Never raw secret-bearing exception text (§7.2).
    network_error_class   VARCHAR(120),
    breaker_state         VARCHAR(20)
                              CHECK (breaker_state IS NULL OR breaker_state IN ('CLOSED','OPEN','HALF_OPEN')),
    -- Bounded diagnostic only; never the full response body by default (§7.2).
    response_fingerprint  VARCHAR(128),
    signing_key_id        VARCHAR(40),
    evidence_ref          VARCHAR(255),
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_delivery_attempt_no UNIQUE (delivery_id, attempt_no)
);

COMMENT ON TABLE integration.webhook_delivery_attempts IS
    'owner:integration-ecosystem | class:B | data_residency:required — ED-2026-08 §7.2 DeliveryAttempt';
COMMENT ON COLUMN integration.webhook_delivery_attempts.network_error_class IS
    'Classified error label only. ED-2026-08 §7.2 forbids raw secret-bearing exception text.';
COMMENT ON COLUMN integration.webhook_delivery_attempts.response_fingerprint IS
    'Bounded hash/metadata for triage. Never the full response body by default (§7.2).';

CREATE INDEX IF NOT EXISTS idx_delivery_attempts_delivery
    ON integration.webhook_delivery_attempts (delivery_id, attempt_no);
CREATE INDEX IF NOT EXISTS idx_delivery_attempts_tenant_time
    ON integration.webhook_delivery_attempts (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_delivery_attempts_outcome
    ON integration.webhook_delivery_attempts (outcome_class, created_at DESC);
