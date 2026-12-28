-- Recurring monthly billing (backend #227) and paid-cycle discounts (#224).
--
-- A subscription is one line's running plan. On the 1st of each month a bill
-- run makes one invoice per account from its active subscriptions. A discount
-- is its own invoice line, before tax, and its cycle counts only when the
-- invoice is settled in full.

-- ─── Settings: who allowed monthly billing for a brand, and how ──────────────
CREATE TABLE IF NOT EXISTS billing.recurring_settings (
    tenant_id     UUID         NOT NULL,
    brand_id      UUID         NOT NULL,
    timezone      VARCHAR(64)  NOT NULL,
    enabled       BOOLEAN      NOT NULL DEFAULT FALSE,
    -- TRUE: runs are issued without a person approving each one. approved_by is
    -- then the approver recorded on every invoice.
    auto_issue    BOOLEAN      NOT NULL DEFAULT FALSE,
    approved_by   VARCHAR(255) NOT NULL,
    reason        TEXT         NOT NULL,
    version       INT          NOT NULL DEFAULT 1,
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, brand_id)
);
COMMENT ON TABLE billing.recurring_settings IS 'owner:billing-invoice | class:B | data_residency:required';

-- ─── Subscriptions ───────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS billing.subscriptions (
    subscription_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    jurisdiction_code     VARCHAR(50)  NOT NULL,
    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,
    -- The activation (or adopted line) the plan belongs to: one plan per line.
    line_reference        VARCHAR(255) NOT NULL,

    -- Price snapshot, read from the catalogue when the plan starts or changes.
    product_id            UUID         NOT NULL,
    price_rule_id         UUID         NOT NULL,
    plan_name             VARCHAR(500) NOT NULL,
    amount_minor_units    BIGINT       NOT NULL CHECK (amount_minor_units > 0),
    currency_code         CHAR(3)      NOT NULL,
    tax_category          VARCHAR(100) NOT NULL,

    status                VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE'
                              CHECK (status IN ('ACTIVE','SUSPENDED','CANCELLED')),
    status_reason         TEXT         NOT NULL DEFAULT '',
    started_on            DATE         NOT NULL,
    next_bill_on          DATE         NOT NULL CHECK (EXTRACT(DAY FROM next_bill_on) = 1),
    cancelled_at          TIMESTAMPTZ,

    version               INT          NOT NULL DEFAULT 1,
    correlation_id        VARCHAR(255) NOT NULL DEFAULT '',
    created_by            VARCHAR(255) NOT NULL,
    updated_by            VARCHAR(255) NOT NULL,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE billing.subscriptions IS 'owner:billing-invoice | class:B | data_residency:required';
CREATE UNIQUE INDEX IF NOT EXISTS uq_subscriptions_live_line
    ON billing.subscriptions (tenant_id, line_reference) WHERE status <> 'CANCELLED';
CREATE INDEX IF NOT EXISTS idx_subscriptions_due
    ON billing.subscriptions (tenant_id, brand_id, next_bill_on) WHERE status = 'ACTIVE';
CREATE INDEX IF NOT EXISTS idx_subscriptions_account ON billing.subscriptions (tenant_id, account_id);

-- ─── Promotions ──────────────────────────────────────────────────────────────
-- Terms never change once ACTIVE: a changed offer is a new promotion version.
CREATE TABLE IF NOT EXISTS billing.promotions (
    promotion_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          UUID         NOT NULL,
    brand_id           UUID         NOT NULL,
    code               VARCHAR(100) NOT NULL,
    promotion_version  INT          NOT NULL CHECK (promotion_version > 0),
    name               VARCHAR(255) NOT NULL,
    percent_bps        INT          NOT NULL CHECK (percent_bps BETWEEN 1 AND 9999),
    max_paid_cycles    INT          NOT NULL CHECK (max_paid_cycles > 0),
    product_ids        UUID[]       NOT NULL CHECK (cardinality(product_ids) > 0),
    combinable         BOOLEAN      NOT NULL DEFAULT FALSE,
    enrol_from         TIMESTAMPTZ  NOT NULL,
    enrol_until        TIMESTAMPTZ  NOT NULL,
    terms_reference    TEXT         NOT NULL,
    status             VARCHAR(20)  NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT','ACTIVE','CLOSED')),
    approved_by        VARCHAR(255) NOT NULL DEFAULT '',
    approved_at        TIMESTAMPTZ,
    created_by         VARCHAR(255) NOT NULL,
    created_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK (enrol_until > enrol_from),
    CHECK (status = 'DRAFT' OR approved_by <> ''),
    UNIQUE (tenant_id, brand_id, code, promotion_version)
);
COMMENT ON TABLE billing.promotions IS 'owner:billing-invoice | class:A | data_residency:required';

CREATE OR REPLACE FUNCTION billing.promotion_terms_immutable() RETURNS TRIGGER AS $$
BEGIN
    IF OLD.status <> 'DRAFT' AND (NEW.percent_bps, NEW.max_paid_cycles, NEW.product_ids, NEW.combinable,
        NEW.enrol_from, NEW.enrol_until, NEW.terms_reference, NEW.code, NEW.promotion_version)
        IS DISTINCT FROM (OLD.percent_bps, OLD.max_paid_cycles, OLD.product_ids, OLD.combinable,
        OLD.enrol_from, OLD.enrol_until, OLD.terms_reference, OLD.code, OLD.promotion_version) THEN
        RAISE EXCEPTION 'promotion % is approved: make a new version instead', OLD.promotion_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER trg_promotion_terms_immutable BEFORE UPDATE ON billing.promotions
    FOR EACH ROW EXECUTE FUNCTION billing.promotion_terms_immutable();

CREATE TABLE IF NOT EXISTS billing.promotion_enrolments (
    enrolment_id     UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        UUID         NOT NULL,
    promotion_id     UUID         NOT NULL REFERENCES billing.promotions(promotion_id) ON DELETE RESTRICT,
    subscription_id  UUID         NOT NULL REFERENCES billing.subscriptions(subscription_id) ON DELETE RESTRICT,
    status           VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','EXHAUSTED','ENDED')),
    end_reason       TEXT         NOT NULL DEFAULT '',
    enrolled_by      VARCHAR(255) NOT NULL,
    enrolled_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    -- Never enrolled twice, so leaving and rejoining cannot restart the count.
    UNIQUE (promotion_id, subscription_id)
);
COMMENT ON TABLE billing.promotion_enrolments IS 'owner:billing-invoice | class:B | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_enrolments_subscription ON billing.promotion_enrolments (tenant_id, subscription_id);

-- One row per invoice a discount was given on. counted_at is set once, when
-- that invoice is settled in full.
CREATE TABLE IF NOT EXISTS billing.promotion_cycles (
    enrolment_id           UUID        NOT NULL REFERENCES billing.promotion_enrolments(enrolment_id) ON DELETE RESTRICT,
    invoice_id             UUID        NOT NULL REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    tenant_id              UUID        NOT NULL,
    discount_minor_units   BIGINT      NOT NULL CHECK (discount_minor_units > 0),
    counted_at             TIMESTAMPTZ,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (enrolment_id, invoice_id)
);
COMMENT ON TABLE billing.promotion_cycles IS 'owner:billing-invoice | class:A | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_promotion_cycles_invoice ON billing.promotion_cycles (tenant_id, invoice_id);

-- ─── Bill runs ───────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS billing.bill_runs (
    bill_run_id    UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      UUID         NOT NULL,
    brand_id       UUID         NOT NULL,
    period_start   DATE         NOT NULL CHECK (EXTRACT(DAY FROM period_start) = 1),
    status         VARCHAR(20)  NOT NULL DEFAULT 'PREPARING'
                       CHECK (status IN ('PREPARING','NEEDS_ATTENTION','READY','ISSUED')),
    created_by     VARCHAR(255) NOT NULL,
    approved_by    VARCHAR(255) NOT NULL DEFAULT '',
    approved_at    TIMESTAMPTZ,
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_id, brand_id, period_start)
);
COMMENT ON TABLE billing.bill_runs IS 'owner:billing-invoice | class:B | data_residency:required';

CREATE TABLE IF NOT EXISTS billing.bill_run_items (
    bill_run_id    UUID         NOT NULL REFERENCES billing.bill_runs(bill_run_id) ON DELETE RESTRICT,
    account_id     UUID         NOT NULL,
    currency_code  CHAR(3)      NOT NULL,
    tenant_id      UUID         NOT NULL,
    invoice_id     UUID         REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    error          TEXT         NOT NULL DEFAULT '',
    updated_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    PRIMARY KEY (bill_run_id, account_id, currency_code)
);
COMMENT ON TABLE billing.bill_run_items IS 'owner:billing-invoice | class:B | data_residency:required';

-- The guard against billing a plan twice for one month, whatever the code does.
CREATE TABLE IF NOT EXISTS billing.billed_periods (
    subscription_id  UUID        NOT NULL REFERENCES billing.subscriptions(subscription_id) ON DELETE RESTRICT,
    period_start     DATE        NOT NULL,
    tenant_id        UUID        NOT NULL,
    invoice_id       UUID        NOT NULL REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (subscription_id, period_start)
);
COMMENT ON TABLE billing.billed_periods IS 'owner:billing-invoice | class:A | data_residency:required';

CREATE TABLE IF NOT EXISTS billing.invoice_counters (
    tenant_id    UUID NOT NULL,
    period_start DATE NOT NULL,
    last_number  INT  NOT NULL,
    PRIMARY KEY (tenant_id, period_start)
);
COMMENT ON TABLE billing.invoice_counters IS 'owner:billing-invoice | class:B | data_residency:required';

-- ─── What reduced an invoice's balance: settled money or a write-off ─────────
CREATE TABLE IF NOT EXISTS billing.invoice_receipts (
    receipt_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          UUID         NOT NULL,
    invoice_id         UUID         NOT NULL REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    kind               VARCHAR(20)  NOT NULL CHECK (kind IN ('SETTLEMENT','WRITE_OFF')),
    -- The payments settlement id, or the write-off's Idempotency-Key.
    reference          VARCHAR(255) NOT NULL,
    amount_minor_units BIGINT       NOT NULL CHECK (amount_minor_units > 0),
    currency_code      CHAR(3)      NOT NULL,
    reason             TEXT         NOT NULL DEFAULT '',
    evidence_id        VARCHAR(255) NOT NULL DEFAULT '',
    created_by         VARCHAR(255) NOT NULL,
    occurred_at        TIMESTAMPTZ  NOT NULL,
    created_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK (kind <> 'WRITE_OFF' OR (reason <> '' AND evidence_id <> '')),
    UNIQUE (tenant_id, kind, reference)
);
COMMENT ON TABLE billing.invoice_receipts IS 'owner:billing-invoice | class:A | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_invoice_receipts_invoice ON billing.invoice_receipts (tenant_id, invoice_id);

ALTER TABLE billing.invoices
    ADD COLUMN IF NOT EXISTS payment_status VARCHAR(20) NOT NULL DEFAULT 'UNPAID'
        CHECK (payment_status IN ('UNPAID','PARTLY_PAID','PAID','WRITTEN_OFF','CREDITED')),
    ADD COLUMN IF NOT EXISTS closed_at TIMESTAMPTZ;

ALTER TABLE billing.invoice_line_items
    ADD COLUMN IF NOT EXISTS line_kind       VARCHAR(20) NOT NULL DEFAULT 'CHARGE'
        CHECK (line_kind IN ('CHARGE','PLAN','DISCOUNT')),
    ADD COLUMN IF NOT EXISTS subscription_id UUID,
    ADD COLUMN IF NOT EXISTS period_start    DATE,
    ADD COLUMN IF NOT EXISTS period_end      DATE;
