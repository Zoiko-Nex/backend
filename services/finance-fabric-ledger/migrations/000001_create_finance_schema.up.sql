-- Finance Fabric & Ledger — Primary Schema
-- Service: finance-fabric-ledger | Domain 12
-- ADR References: ZN-ADR-007, ZN-ADR-009, ZN-ADR-010, ZN-ADR-011
--
-- Double-entry journal ledger. All entries are Class A — append-only.
-- Corrections are made by reversal journal entries, never by UPDATE.

CREATE SCHEMA IF NOT EXISTS finance;

-- ─── Journal Entries — Class A ────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS finance.journal_entries (
    journal_entry_id      UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50)  NOT NULL DEFAULT '',

    entry_type            VARCHAR(50)  NOT NULL
                              CHECK (entry_type IN ('INVOICE','PAYMENT','CREDIT_NOTE','DEBIT_NOTE','REFUND','ADJUSTMENT','SETTLEMENT','WRITE_OFF','REVERSAL')),
    source_aggregate_type VARCHAR(100) NOT NULL,
    source_aggregate_id   UUID         NOT NULL,

    -- ADR-011: exact money
    total_debit_minor_units  BIGINT    NOT NULL,
    total_credit_minor_units BIGINT    NOT NULL,
    currency_code            CHAR(3)   NOT NULL,

    -- Must balance: total_debit = total_credit
    CONSTRAINT chk_entry_balanced CHECK (total_debit_minor_units = total_credit_minor_units),

    description           TEXT,
    reversal_of_entry_id  UUID,  -- if this entry reverses another
    policy_version_id     VARCHAR(100),
    evidence_id           VARCHAR(255),
    ledger_period         VARCHAR(20),  -- e.g. '2026-06' for monthly period reporting
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),

    posted_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version               INT          NOT NULL DEFAULT 1,
    created_by            VARCHAR(255) NOT NULL DEFAULT 'SYSTEM'
);

COMMENT ON TABLE finance.journal_entries IS
    'owner:finance-fabric-ledger | class:A | data_residency:required';

COMMENT ON CONSTRAINT chk_entry_balanced ON finance.journal_entries IS
    'Double-entry invariant: debits must equal credits.';

CREATE INDEX IF NOT EXISTS idx_journal_tenant   ON finance.journal_entries (tenant_id, posted_at DESC);
CREATE INDEX IF NOT EXISTS idx_journal_source   ON finance.journal_entries (source_aggregate_type, source_aggregate_id);
CREATE INDEX IF NOT EXISTS idx_journal_period   ON finance.journal_entries (tenant_id, ledger_period);

-- ─── Ledger Lines — Class A ───────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS finance.ledger_lines (
    ledger_line_id        UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    journal_entry_id      UUID         NOT NULL REFERENCES finance.journal_entries(journal_entry_id),
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    account_code          VARCHAR(50)  NOT NULL,  -- GL account code (AR, Revenue, Tax Payable, etc.)
    account_name          VARCHAR(255) NOT NULL,
    debit_credit          CHAR(1)      NOT NULL CHECK (debit_credit IN ('D','C')),

    -- ADR-011: exact money
    amount_minor_units    BIGINT       NOT NULL,
    currency_code         CHAR(3)      NOT NULL,

    tax_category          VARCHAR(100),
    description           TEXT,
    posted_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE finance.ledger_lines IS
    'owner:finance-fabric-ledger | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_ledger_lines_entry   ON finance.ledger_lines (journal_entry_id);
CREATE INDEX IF NOT EXISTS idx_ledger_lines_account ON finance.ledger_lines (tenant_id, account_code, posted_at DESC);

-- ─── Outbox ───────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS finance.outbox (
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

COMMENT ON TABLE finance.outbox IS
    'owner:finance-fabric-ledger | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_finance_outbox_pending ON finance.outbox (created_at ASC) WHERE status = 'PENDING';
