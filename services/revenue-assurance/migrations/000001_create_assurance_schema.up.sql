-- Revenue Assurance — Primary Schema
-- Service: revenue-assurance | Domain 14
-- ADR References: ZN-ADR-007, ZN-ADR-009, ZN-ADR-010
--
-- Revenue Assurance is read-only against other domains.
-- It owns only its reconciliation run results and leakage cases (Class B).
-- It MUST NOT write to any other domain's tables.

CREATE SCHEMA IF NOT EXISTS assurance;

-- ─── Reconciliation Runs — Class B ────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS assurance.reconciliation_runs (
    run_id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    run_type              VARCHAR(100) NOT NULL
                              CHECK (run_type IN ('USAGE_TO_RATING','RATING_TO_BILLING','BILLING_TO_PAYMENT','PAYMENT_TO_SETTLEMENT','FULL_CHAIN')),
    period_start          TIMESTAMPTZ  NOT NULL,
    period_end            TIMESTAMPTZ  NOT NULL,

    status                VARCHAR(50)  NOT NULL DEFAULT 'RUNNING'
                              CHECK (status IN ('RUNNING','COMPLETED','FAILED','PARTIAL')),

    -- Counts and amounts checked
    records_checked       BIGINT       NOT NULL DEFAULT 0,
    records_matched       BIGINT       NOT NULL DEFAULT 0,
    records_mismatched    BIGINT       NOT NULL DEFAULT 0,
    records_missing       BIGINT       NOT NULL DEFAULT 0,

    leakage_cases_opened  INT          NOT NULL DEFAULT 0,
    summary_notes         TEXT,
    correlation_id        VARCHAR(255),
    started_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    completed_at          TIMESTAMPTZ,
    version               INT          NOT NULL DEFAULT 1
);

COMMENT ON TABLE assurance.reconciliation_runs IS
    'owner:revenue-assurance | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_reconciliation_tenant ON assurance.reconciliation_runs (tenant_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_reconciliation_status ON assurance.reconciliation_runs (tenant_id, status);

-- ─── Leakage Cases — Class B ──────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS assurance.leakage_cases (
    leakage_case_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    run_id                UUID         NOT NULL,
    leakage_type          VARCHAR(100) NOT NULL,  -- 'UNRATED_USAGE','UNINVOICED_CHARGE','UNSETTLED_PAYMENT','TAX_DISCREPANCY'
    severity              VARCHAR(50)  NOT NULL DEFAULT 'MEDIUM'
                              CHECK (severity IN ('CRITICAL','HIGH','MEDIUM','LOW')),
    status                VARCHAR(50)  NOT NULL DEFAULT 'OPEN'
                              CHECK (status IN ('OPEN','UNDER_INVESTIGATION','RESOLVED','WRITTEN_OFF','FALSE_POSITIVE')),

    -- Source reference
    source_aggregate_type VARCHAR(100),
    source_aggregate_id   UUID,
    description           TEXT         NOT NULL,

    -- Amount of leakage detected (may be null if purely a count discrepancy)
    leakage_amount_minor_units BIGINT,
    currency_code         CHAR(3),

    resolution_notes      TEXT,
    assigned_to           VARCHAR(255),
    correlation_id        VARCHAR(255),
    detected_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    resolved_at           TIMESTAMPTZ,
    version               INT          NOT NULL DEFAULT 1
);

COMMENT ON TABLE assurance.leakage_cases IS
    'owner:revenue-assurance | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_leakage_tenant   ON assurance.leakage_cases (tenant_id, status, detected_at DESC);
CREATE INDEX IF NOT EXISTS idx_leakage_run      ON assurance.leakage_cases (run_id);
CREATE INDEX IF NOT EXISTS idx_leakage_severity ON assurance.leakage_cases (tenant_id, severity, status);
