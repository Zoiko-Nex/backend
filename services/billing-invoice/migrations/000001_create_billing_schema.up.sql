-- Billing & Invoice — Primary Schema
-- Service: billing-invoice | Domain 9
-- ADR References: ZN-ADR-007, ZN-ADR-009, ZN-ADR-010, ZN-ADR-011
--
-- Invoices are Class A once ISSUED — no monetary field may be modified post-issuance.
-- Corrections are made ONLY through credit notes, debit notes, or cancel-and-reissue workflows.

CREATE SCHEMA IF NOT EXISTS billing;

-- ─── Bill Cycles — Class B ────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS billing.bill_cycles (
    bill_cycle_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50)  NOT NULL DEFAULT '',

    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,

    cycle_type            VARCHAR(50)  NOT NULL DEFAULT 'MONTHLY'
                              CHECK (cycle_type IN ('MONTHLY','QUARTERLY','ANNUAL','CUSTOM')),
    cycle_start_at        TIMESTAMPTZ  NOT NULL,
    cycle_end_at          TIMESTAMPTZ  NOT NULL,
    status                VARCHAR(50)  NOT NULL DEFAULT 'OPEN'
                              CHECK (status IN ('OPEN','CLOSED','INVOICED')),

    version               INT          NOT NULL DEFAULT 1,
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE billing.bill_cycles IS
    'owner:billing-invoice | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_bill_cycles_account ON billing.bill_cycles (tenant_id, account_id, status);
CREATE INDEX IF NOT EXISTS idx_bill_cycles_open    ON billing.bill_cycles (tenant_id, status, cycle_end_at);

-- ─── Invoices — Class A (immutable after ISSUED) ──────────────────────────────

CREATE TABLE IF NOT EXISTS billing.invoices (
    invoice_id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50)  NOT NULL DEFAULT '',

    bill_cycle_id         UUID,
    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,

    -- Invoice number (human-readable, unique per tenant)
    invoice_number        VARCHAR(100) NOT NULL,

    -- State machine: DRAFT → PENDING_APPROVAL → ISSUED → CANCELLED
    status                VARCHAR(50)  NOT NULL DEFAULT 'DRAFT'
                              CHECK (status IN ('DRAFT','PENDING_APPROVAL','ISSUED','CANCELLED')),

    -- ADR-011: all amounts in integer minor units
    subtotal_minor_units  BIGINT       NOT NULL DEFAULT 0,
    tax_amount_minor_units BIGINT      NOT NULL DEFAULT 0,
    total_minor_units     BIGINT       NOT NULL DEFAULT 0,
    currency_code         CHAR(3)      NOT NULL,
    rounding_policy_id    VARCHAR(100) NOT NULL DEFAULT 'HALF_UP',

    -- FX snapshot (if cross-currency billing occurred)
    fx_rate_id            VARCHAR(255),
    fx_rate_source        VARCHAR(100),
    fx_rate_timestamp     TIMESTAMPTZ,
    fx_base_currency      CHAR(3),
    fx_target_currency    CHAR(3),
    fx_rate_value         NUMERIC(24,10),

    -- Language / localisation
    invoice_language_code VARCHAR(10)  NOT NULL DEFAULT 'en',
    invoice_locale_code   VARCHAR(20)  NOT NULL DEFAULT 'en-US',
    template_version_id   VARCHAR(100),
    legal_text_version_id VARCHAR(100),

    -- Tax reference
    tax_decision_id       VARCHAR(255),

    -- Timing
    issue_date            DATE,
    due_date              DATE,
    issued_at             TIMESTAMPTZ,

    -- Class A extensions
    immutable_after_status VARCHAR(50) DEFAULT 'ISSUED',
    policy_version_id     VARCHAR(100),
    workflow_id           VARCHAR(255),
    approval_id           VARCHAR(255),
    ledger_entry_id       VARCHAR(255),
    evidence_id           VARCHAR(255),

    -- Tracing
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    trace_id              VARCHAR(255),
    version               INT          NOT NULL DEFAULT 1,
    created_by            VARCHAR(255),
    updated_by            VARCHAR(255),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE billing.invoices IS
    'owner:billing-invoice | class:A | data_residency:required';

COMMENT ON COLUMN billing.invoices.immutable_after_status IS
    'No monetary field (subtotal, tax, total, currency) may be updated once status = ISSUED. Enforced at application layer.';

COMMENT ON COLUMN billing.invoices.evidence_id IS
    'Required before issuance event is published. Empty until Evidence Ledger appends the issuance record.';

CREATE UNIQUE INDEX IF NOT EXISTS idx_invoices_number_tenant ON billing.invoices (invoice_number, tenant_id);
CREATE INDEX        IF NOT EXISTS idx_invoices_account       ON billing.invoices (tenant_id, account_id, status);
CREATE INDEX        IF NOT EXISTS idx_invoices_cycle         ON billing.invoices (tenant_id, bill_cycle_id);

-- ─── Invoice Line Items — Class A ─────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS billing.invoice_line_items (
    line_item_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    invoice_id            UUID         NOT NULL REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    rated_charge_id       UUID,             -- reference to rating.rated_charges
    product_id            UUID,
    catalog_version_id    VARCHAR(100),
    line_description      TEXT         NOT NULL,
    usage_type            VARCHAR(50),
    quantity              NUMERIC(18,4),
    quantity_unit         VARCHAR(20),

    -- ADR-011: exact money
    unit_amount_minor_units   BIGINT   NOT NULL,
    line_amount_minor_units   BIGINT   NOT NULL,
    tax_amount_minor_units    BIGINT   NOT NULL DEFAULT 0,
    total_amount_minor_units  BIGINT   NOT NULL,
    currency_code         CHAR(3)      NOT NULL,

    tax_category          VARCHAR(100),
    tax_decision_id       VARCHAR(255),

    sort_order            INT          NOT NULL DEFAULT 0,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE billing.invoice_line_items IS
    'owner:billing-invoice | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_line_items_invoice ON billing.invoice_line_items (invoice_id);

-- ─── Credit Notes — Class A ───────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS billing.credit_notes (
    credit_note_id        UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    invoice_id            UUID         NOT NULL REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    credit_note_number    VARCHAR(100) NOT NULL,
    reason_code           VARCHAR(100) NOT NULL,
    reason_description    TEXT,

    -- ADR-011: exact money
    amount_minor_units    BIGINT       NOT NULL,
    tax_credit_minor_units BIGINT      NOT NULL DEFAULT 0,
    total_credit_minor_units BIGINT    NOT NULL,
    currency_code         CHAR(3)      NOT NULL,

    status                VARCHAR(50)  NOT NULL DEFAULT 'ISSUED'
                              CHECK (status IN ('ISSUED','APPLIED','REFUNDED','VOIDED')),

    tax_decision_id       VARCHAR(255),
    evidence_id           VARCHAR(255),
    correlation_id        VARCHAR(255),
    issued_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version               INT          NOT NULL DEFAULT 1
);

COMMENT ON TABLE billing.credit_notes IS
    'owner:billing-invoice | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_credit_notes_invoice ON billing.credit_notes (invoice_id);
CREATE INDEX IF NOT EXISTS idx_credit_notes_tenant  ON billing.credit_notes (tenant_id, issued_at DESC);

-- ─── Debit Notes — Class A ────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS billing.debit_notes (
    debit_note_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    invoice_id            UUID         NOT NULL REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    debit_note_number     VARCHAR(100) NOT NULL,
    reason_code           VARCHAR(100) NOT NULL,
    reason_description    TEXT,

    -- ADR-011: exact money
    amount_minor_units    BIGINT       NOT NULL,
    tax_debit_minor_units BIGINT       NOT NULL DEFAULT 0,
    total_debit_minor_units BIGINT     NOT NULL,
    currency_code         CHAR(3)      NOT NULL,

    status                VARCHAR(50)  NOT NULL DEFAULT 'ISSUED'
                              CHECK (status IN ('ISSUED','APPLIED','DISPUTED','VOIDED')),

    tax_decision_id       VARCHAR(255),
    evidence_id           VARCHAR(255),
    correlation_id        VARCHAR(255),
    issued_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version               INT          NOT NULL DEFAULT 1
);

COMMENT ON TABLE billing.debit_notes IS
    'owner:billing-invoice | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_debit_notes_invoice ON billing.debit_notes (invoice_id);

-- ─── Outbox ───────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS billing.outbox (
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

COMMENT ON TABLE billing.outbox IS
    'owner:billing-invoice | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_billing_outbox_pending ON billing.outbox (created_at ASC) WHERE status = 'PENDING';
