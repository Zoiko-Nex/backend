-- Revenue Assurance — Primary Schema
-- Service: revenue-assurance | Domain 14
-- ADR References: ZN-ADR-007, ZN-ADR-009, ZN-ADR-010, ZN-ADR-011
--
-- Revenue Assurance is read-only against other domains.
-- It owns only its reconciliation run results and leakage cases (Class B).
-- It MUST NOT write to any other domain's tables.
--
-- P1-9: Revenue Assurance detects leakage; Fraud detects abusive behavior.
--       They may share case management but must not be the same engine.
--
-- Money Trace (Build Contract §9):
--   Product Rule → Usage → Rating → Tax → Invoice → Payment → Settlement → Ledger → Evidence

CREATE SCHEMA IF NOT EXISTS assurance;

-- ─── Reconciliation Runs — Class B ────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS assurance.reconciliation_runs (
    run_id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    country_code          VARCHAR(10)  NOT NULL DEFAULT '',
    jurisdiction_code     VARCHAR(50)  NOT NULL DEFAULT '',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    run_type              VARCHAR(100) NOT NULL
                              CHECK (run_type IN ('USAGE_TO_RATING','RATING_TO_BILLING','BILLING_TO_PAYMENT','PAYMENT_TO_SETTLEMENT','FULL_CHAIN')),
    period_start          TIMESTAMPTZ  NOT NULL,
    period_end            TIMESTAMPTZ  NOT NULL,

    status                VARCHAR(50)  NOT NULL DEFAULT 'RUNNING'
                              CHECK (status IN ('RUNNING','COMPLETED','FAILED','PARTIAL')),

    -- Result counts
    records_checked       BIGINT       NOT NULL DEFAULT 0,
    records_matched       BIGINT       NOT NULL DEFAULT 0,
    records_mismatched    BIGINT       NOT NULL DEFAULT 0,
    records_missing       BIGINT       NOT NULL DEFAULT 0,

    leakage_cases_opened  INT          NOT NULL DEFAULT 0,
    summary_notes         TEXT,
    error_details         TEXT,

    -- Mandatory schema baseline (Appendix A)
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(255),
    trace_id              VARCHAR(255),
    evidence_id           VARCHAR(255),

    version               INT          NOT NULL DEFAULT 1,
    started_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    completed_at          TIMESTAMPTZ,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMPTZ,  -- Soft delete only (Class B)
    deleted_by            VARCHAR(255)
);

COMMENT ON TABLE assurance.reconciliation_runs IS
    'owner:revenue-assurance | class:B | data_residency:required | state_machine:RUNNING→COMPLETED/FAILED/PARTIAL';

CREATE INDEX IF NOT EXISTS idx_reconciliation_tenant ON assurance.reconciliation_runs (tenant_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_reconciliation_status ON assurance.reconciliation_runs (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_reconciliation_type   ON assurance.reconciliation_runs (tenant_id, run_type, status);

-- ─── Leakage Cases — Class B ──────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS assurance.leakage_cases (
    leakage_case_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    country_code          VARCHAR(10)  NOT NULL DEFAULT '',
    jurisdiction_code     VARCHAR(50)  NOT NULL DEFAULT '',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    run_id                UUID         NOT NULL REFERENCES assurance.reconciliation_runs(run_id),
    leakage_type          VARCHAR(100) NOT NULL
                              CHECK (leakage_type IN ('UNRATED_USAGE','UNINVOICED_CHARGE','UNSETTLED_PAYMENT','TAX_DISCREPANCY','SETTLEMENT_GAP','LEDGER_MISMATCH','EVIDENCE_MISSING')),
    severity              VARCHAR(50)  NOT NULL DEFAULT 'MEDIUM'
                              CHECK (severity IN ('CRITICAL','HIGH','MEDIUM','LOW')),
    status                VARCHAR(50)  NOT NULL DEFAULT 'OPEN'
                              CHECK (status IN ('OPEN','UNDER_INVESTIGATION','RESOLVED','WRITTEN_OFF','FALSE_POSITIVE')),

    -- Source reference — cross-domain foreign key (read-only reference)
    -- RA never writes to these aggregates, only stores IDs for tracing.
    source_aggregate_type VARCHAR(100),
    source_aggregate_id   UUID,
    description           TEXT         NOT NULL,

    -- Financial impact — exact money per ZN-ADR-011
    -- Uses integer minor units (e.g., cents) + ISO 4217 currency code.
    -- NULL if the leakage is purely a count discrepancy.
    leakage_amount_minor_units BIGINT,
    currency_code         CHAR(3),

    resolution_notes      TEXT,
    assigned_to           VARCHAR(255),

    -- Mandatory schema baseline (Appendix A)
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(255),
    trace_id              VARCHAR(255),
    evidence_id           VARCHAR(255),

    version               INT          NOT NULL DEFAULT 1,
    detected_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    resolved_at           TIMESTAMPTZ,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMPTZ,  -- Soft delete only (Class B)
    deleted_by            VARCHAR(255)
);

COMMENT ON TABLE assurance.leakage_cases IS
    'owner:revenue-assurance | class:B | data_residency:required | state_machine:OPEN→UNDER_INVESTIGATION→RESOLVED/WRITTEN_OFF/FALSE_POSITIVE';

COMMENT ON COLUMN assurance.leakage_cases.leakage_amount_minor_units IS
    'ZN-ADR-011: integer minor units (e.g. cents). Never float/double. Attach ISO 4217 currency via currency_code.';

CREATE INDEX IF NOT EXISTS idx_leakage_tenant     ON assurance.leakage_cases (tenant_id, status, detected_at DESC);
CREATE INDEX IF NOT EXISTS idx_leakage_run        ON assurance.leakage_cases (run_id);
CREATE INDEX IF NOT EXISTS idx_leakage_severity   ON assurance.leakage_cases (tenant_id, severity, status);
CREATE INDEX IF NOT EXISTS idx_leakage_type       ON assurance.leakage_cases (tenant_id, leakage_type, status);
CREATE INDEX IF NOT EXISTS idx_leakage_currency   ON assurance.leakage_cases (tenant_id, currency_code) WHERE leakage_amount_minor_units IS NOT NULL;

-- ─── Assurance Rules — Class B ────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS assurance.assurance_rules (
    rule_id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    name                  VARCHAR(255) NOT NULL,
    description           TEXT,
    rule_type             VARCHAR(50)  NOT NULL
                              CHECK (rule_type IN ('COMPLETENESS','ACCURACY','TIMELINESS','THRESHOLD','PATTERN')),
    status                VARCHAR(50)  NOT NULL DEFAULT 'DRAFT'
                              CHECK (status IN ('DRAFT','ACTIVE','DISABLED','ARCHIVED')),

    config_json           JSONB        NOT NULL,
    applicable_run_type   VARCHAR(100), -- Which run types this rule applies to (NULL = all)

    correlation_id        VARCHAR(255),
    evidence_id           VARCHAR(255),

    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255)
);

COMMENT ON TABLE assurance.assurance_rules IS
    'owner:revenue-assurance | class:B | data_residency:required | state_machine:DRAFT→ACTIVE→DISABLED→ARCHIVED';

CREATE INDEX IF NOT EXISTS idx_assurance_rules_tenant ON assurance.assurance_rules (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_assurance_rules_active ON assurance.assurance_rules (tenant_id) WHERE status = 'ACTIVE';

-- ─── Outbox ───────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS assurance.outbox (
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

COMMENT ON TABLE assurance.outbox IS
    'owner:revenue-assurance | class:B | data_residency:required | pattern:transactional_outbox';

CREATE INDEX IF NOT EXISTS idx_assurance_outbox_pending ON assurance.outbox (created_at ASC) WHERE status = 'PENDING';

-- ─── Idempotency Store ────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS assurance.idempotency (
    idempotency_key  VARCHAR(255) PRIMARY KEY,
    tenant_id        UUID         NOT NULL,
    request_hash     VARCHAR(255) NOT NULL,
    response_json    JSONB        NOT NULL,
    status_code      INT          NOT NULL,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    expires_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW() + INTERVAL '24 hours'
);

COMMENT ON TABLE assurance.idempotency IS
    'owner:revenue-assurance | class:B | purpose:request_deduplication_per_P1-4';

CREATE INDEX IF NOT EXISTS idx_assurance_idempotency_tenant ON assurance.idempotency (tenant_id, created_at DESC);
-- Plain index on expires_at; a partial predicate `WHERE expires_at < NOW()` is
-- rejected by Postgres (NOW() is not IMMUTABLE). The full index serves the
-- expiry-sweep range query equally well.
CREATE INDEX IF NOT EXISTS idx_assurance_idempotency_expiry ON assurance.idempotency (expires_at);
