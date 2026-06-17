-- Partner Settlement — Primary Schema
-- Service: partner-settlement | Domain 11
-- ADR References: ZN-ADR-007, ZN-ADR-009, ZN-ADR-010, ZN-ADR-011
--
-- Domain 11 owns: Partner cost lineage, revenue share, commissions,
-- wholesale charges, carrier settlement, partner statements, settlement disputes.
--
-- Every partner-cost charge carries cost lineage at rating time (Build Contract §8).
-- Money uses integer minor_units + ISO 4217 currency_code (ZN-ADR-011).
--
-- Class A: partner_cost_lines — append-only, corrections by reversal only.
-- Class B: settlement_runs, settlement_disputes, outbox — state-machine controlled, soft delete.
--
-- Money Trace (Build Contract §9):
--   Product Rule → Usage → Rating → Tax → Invoice → Payment → **Settlement** → Ledger → Evidence

CREATE SCHEMA IF NOT EXISTS settlement;

-- ═══════════════════════════════════════════════════════════════════════════
-- PARTNER COST LINES — Class A (Financial Truth, Append-Only)
-- ═══════════════════════════════════════════════════════════════════════════

CREATE TABLE IF NOT EXISTS settlement.partner_cost_lines (
    cost_line_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    country_code          VARCHAR(10)  NOT NULL DEFAULT '',
    jurisdiction_code     VARCHAR(50)  NOT NULL DEFAULT '',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    partner_id            UUID         NOT NULL,
    partner_name          VARCHAR(255) NOT NULL,

    -- Source tracing — rated charge that spawned this cost (read-only cross-domain ref)
    rated_charge_id       UUID,
    invoice_id            UUID,

    settlement_type       VARCHAR(50)  NOT NULL
                              CHECK (settlement_type IN ('WHOLESALE_COST','REVENUE_SHARE','COMMISSION','CARRIER_COST','ILD_COST','DEVICE_PROTECTION')),
    status                VARCHAR(50)  NOT NULL DEFAULT 'ACTIVE'
                              CHECK (status IN ('ACTIVE','REVERSED')),

    -- ADR-011: exact money — integer minor units + ISO 4217
    cost_amount_minor_units    BIGINT  NOT NULL,
    revenue_amount_minor_units BIGINT,
    share_percentage           NUMERIC(7,4),
    currency_code              CHAR(3)      NOT NULL,
    rounding_policy_id         VARCHAR(100) NOT NULL DEFAULT 'HALF_UP',

    -- FX fields (for cross-currency partner settlements)
    fx_rate_id            VARCHAR(255),
    fx_rate_timestamp     TIMESTAMPTZ,

    settlement_period     VARCHAR(20),

    -- Reversal link — Class A correction by reversal only (P1-1 / Appendix B)
    reversed_cost_line_id UUID,
    reversal_reason       TEXT,

    -- Mandatory schema baseline (Appendix A)
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(255),
    trace_id              VARCHAR(255),
    evidence_id           VARCHAR(255),

    -- Class A extensions (Appendix A)
    ledger_entry_id       VARCHAR(255),
    policy_version_id     VARCHAR(255),
    workflow_id           VARCHAR(255),
    immutable_after_status VARCHAR(50),

    version               INT          NOT NULL DEFAULT 1,
    recorded_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255)
    -- No deleted_at — Class A data is never deleted
);

COMMENT ON TABLE settlement.partner_cost_lines IS
    'owner:partner-settlement | class:A | data_residency:required | append_only:true | corrections:reversal_only';

COMMENT ON COLUMN settlement.partner_cost_lines.cost_amount_minor_units IS
    'ZN-ADR-011: integer minor units (e.g. cents). Never float/double.';

COMMENT ON COLUMN settlement.partner_cost_lines.reversed_cost_line_id IS
    'Class A correction: if set, this line is a reversal of the referenced cost line.';

CREATE INDEX IF NOT EXISTS idx_settlement_tenant   ON settlement.partner_cost_lines (tenant_id, recorded_at DESC);
CREATE INDEX IF NOT EXISTS idx_settlement_partner  ON settlement.partner_cost_lines (partner_id, recorded_at DESC);
CREATE INDEX IF NOT EXISTS idx_settlement_type     ON settlement.partner_cost_lines (tenant_id, settlement_type, status);
CREATE INDEX IF NOT EXISTS idx_settlement_status   ON settlement.partner_cost_lines (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_settlement_currency ON settlement.partner_cost_lines (tenant_id, currency_code) WHERE status = 'ACTIVE';
CREATE INDEX IF NOT EXISTS idx_settlement_reversal ON settlement.partner_cost_lines (reversed_cost_line_id) WHERE reversed_cost_line_id IS NOT NULL;

-- ═══════════════════════════════════════════════════════════════════════════
-- SETTLEMENT RUNS — Class B (Operational Truth)
-- ═══════════════════════════════════════════════════════════════════════════

CREATE TABLE IF NOT EXISTS settlement.settlement_runs (
    run_id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    country_code          VARCHAR(10)  NOT NULL DEFAULT '',
    jurisdiction_code     VARCHAR(50)  NOT NULL DEFAULT '',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    partner_id            UUID         NOT NULL,
    partner_name          VARCHAR(255) NOT NULL,
    status                VARCHAR(50)  NOT NULL DEFAULT 'DRAFT'
                              CHECK (status IN ('DRAFT','CALCULATED','UNDER_REVIEW','APPROVED','SETTLED','DISPUTED')),

    period_start          TIMESTAMPTZ  NOT NULL,
    period_end            TIMESTAMPTZ  NOT NULL,

    -- Financial summary — exact money per ZN-ADR-011
    total_cost_minor_units     BIGINT  NOT NULL DEFAULT 0,
    total_revenue_minor_units  BIGINT  NOT NULL DEFAULT 0,
    net_settlement_minor_units BIGINT  NOT NULL DEFAULT 0,
    currency_code              CHAR(3) NOT NULL DEFAULT 'USD',
    cost_line_count            INT     NOT NULL DEFAULT 0,

    statement_ref         VARCHAR(255),
    notes                 TEXT,
    dispute_reason        TEXT,

    -- Mandatory schema baseline (Appendix A)
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(255),
    trace_id              VARCHAR(255),
    evidence_id           VARCHAR(255),

    version               INT          NOT NULL DEFAULT 1,
    calculated_at         TIMESTAMPTZ,
    approved_at           TIMESTAMPTZ,
    settled_at            TIMESTAMPTZ,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255)
);

COMMENT ON TABLE settlement.settlement_runs IS
    'owner:partner-settlement | class:B | data_residency:required | state_machine:DRAFT→CALCULATED→UNDER_REVIEW→APPROVED→SETTLED (DISPUTED branch)';

CREATE INDEX IF NOT EXISTS idx_run_tenant   ON settlement.settlement_runs (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_run_partner  ON settlement.settlement_runs (tenant_id, partner_id, status);
CREATE INDEX IF NOT EXISTS idx_run_status   ON settlement.settlement_runs (tenant_id, status);

-- ═══════════════════════════════════════════════════════════════════════════
-- SETTLEMENT DISPUTES — Class B (Operational Truth)
-- ═══════════════════════════════════════════════════════════════════════════

CREATE TABLE IF NOT EXISTS settlement.settlement_disputes (
    dispute_id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    run_id                UUID         NOT NULL REFERENCES settlement.settlement_runs(run_id),
    partner_id            UUID         NOT NULL,
    status                VARCHAR(50)  NOT NULL DEFAULT 'OPEN'
                              CHECK (status IN ('OPEN','UNDER_INVESTIGATION','RESOLVED','REJECTED','ESCALATED')),

    reason                TEXT         NOT NULL,
    resolution_notes      TEXT,
    assigned_to           VARCHAR(255),

    -- Financial impact of resolution (amount adjusted)
    adjustment_amount_minor_units BIGINT,
    currency_code         CHAR(3),

    correlation_id        VARCHAR(255),
    evidence_id           VARCHAR(255),

    version               INT          NOT NULL DEFAULT 1,
    opened_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    resolved_at           TIMESTAMPTZ,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255)
);

COMMENT ON TABLE settlement.settlement_disputes IS
    'owner:partner-settlement | class:B | data_residency:required | state_machine:OPEN→UNDER_INVESTIGATION→RESOLVED/REJECTED/ESCALATED';

CREATE INDEX IF NOT EXISTS idx_dispute_tenant ON settlement.settlement_disputes (tenant_id, status, opened_at DESC);
CREATE INDEX IF NOT EXISTS idx_dispute_run    ON settlement.settlement_disputes (run_id);

-- ═══════════════════════════════════════════════════════════════════════════
-- OUTBOX — Transactional Outbox (ZN-ADR-010)
-- ═══════════════════════════════════════════════════════════════════════════

CREATE TABLE IF NOT EXISTS settlement.outbox (
    id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type  VARCHAR(100) NOT NULL,
    aggregate_id    UUID         NOT NULL,
    event_type      VARCHAR(255) NOT NULL,
    payload_json    JSONB        NOT NULL,
    status          VARCHAR(50)  NOT NULL DEFAULT 'PENDING'
                        CHECK (status IN ('PENDING','PROCESSED','FAILED')),
    retry_count     INT          NOT NULL DEFAULT 0,
    last_error      TEXT,
    schema_version  VARCHAR(20)  NOT NULL DEFAULT 'v1',
    tenant_id       UUID,
    brand_id        UUID,
    processed_at    TIMESTAMPTZ,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE settlement.outbox IS
    'owner:partner-settlement | class:B | data_residency:required | pattern:transactional_outbox';

CREATE INDEX IF NOT EXISTS idx_settlement_outbox_pending ON settlement.outbox (created_at ASC) WHERE status = 'PENDING';

-- ═══════════════════════════════════════════════════════════════════════════
-- IDEMPOTENCY STORE (P1-4)
-- ═══════════════════════════════════════════════════════════════════════════

CREATE TABLE IF NOT EXISTS settlement.idempotency (
    idempotency_key  VARCHAR(255) PRIMARY KEY,
    tenant_id        UUID         NOT NULL,
    request_hash     VARCHAR(255) NOT NULL,
    response_json    JSONB        NOT NULL,
    status_code      INT          NOT NULL,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    expires_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW() + INTERVAL '24 hours'
);

COMMENT ON TABLE settlement.idempotency IS
    'owner:partner-settlement | class:B | purpose:request_deduplication_per_P1-4';

CREATE INDEX IF NOT EXISTS idx_settlement_idempotency_tenant ON settlement.idempotency (tenant_id, created_at DESC);
-- Plain index on expires_at; a partial predicate `WHERE expires_at < NOW()` is
-- rejected by Postgres (NOW() is not IMMUTABLE). The full index serves the
-- expiry-sweep range query (DELETE ... WHERE expires_at < now()) equally well.
CREATE INDEX IF NOT EXISTS idx_settlement_idempotency_expiry ON settlement.idempotency (expires_at);
