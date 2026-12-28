-- A customer's bank taking a payment of a bill back (#61, #224; ZN-CLO-61-DEC-001
-- section 7). While one is open the bill is not refunded. Its outcome, and what
-- becomes of the bill and the discount month, is the tenant's decision.
CREATE TABLE IF NOT EXISTS billing.payment_reversals (
    reversal_id           UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    invoice_id            UUID         NOT NULL REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    invoice_number        VARCHAR(100) NOT NULL,
    payment_id            UUID         NOT NULL, -- payments' payment_intent_id
    reference             VARCHAR(255) NOT NULL CHECK (reference <> ''), -- the payment company's event id
    amount_minor_units    BIGINT       NOT NULL CHECK (amount_minor_units > 0),
    currency_code         CHAR(3)      NOT NULL,
    reported_at           TIMESTAMPTZ  NOT NULL,
    status                VARCHAR(20)  NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','CUSTOMER_WON','TENANT_WON')),
    bill                  VARCHAR(20)  NOT NULL DEFAULT '' CHECK (bill IN ('','OWED','CLOSED')),
    discount_month        VARCHAR(20)  NOT NULL DEFAULT '' CHECK (discount_month IN ('','KEEP','GIVE_BACK')),
    reason                TEXT         NOT NULL DEFAULT '',
    decided_by            VARCHAR(255) NOT NULL DEFAULT '',
    decided_at            TIMESTAMPTZ,
    evidence_id           VARCHAR(255) NOT NULL DEFAULT '',
    credit_note_id        UUID         REFERENCES billing.credit_notes(credit_note_id) ON DELETE RESTRICT,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK (status = 'OPEN' OR (decided_by <> '' AND reason <> '' AND evidence_id <> '')),
    CHECK ((status = 'CUSTOMER_WON') = (bill <> '')),
    CHECK (discount_month <> 'GIVE_BACK' OR bill = 'CLOSED'),
    UNIQUE (tenant_id, reference)
);
COMMENT ON TABLE billing.payment_reversals IS 'owner:billing-invoice | class:A | data_residency:required';
CREATE UNIQUE INDEX IF NOT EXISTS uq_payment_reversals_one_open ON billing.payment_reversals (tenant_id, payment_id) WHERE status = 'OPEN';
CREATE INDEX IF NOT EXISTS idx_payment_reversals_invoice ON billing.payment_reversals (tenant_id, invoice_id);

ALTER TABLE billing.invoice_receipts DROP CONSTRAINT IF EXISTS invoice_receipts_kind_check;
ALTER TABLE billing.invoice_receipts ADD CONSTRAINT invoice_receipts_kind_check CHECK (kind IN ('SETTLEMENT','WRITE_OFF','REFUND','REVERSAL'));
ALTER TABLE billing.promotion_cycles
    ADD COLUMN IF NOT EXISTS restored_by_reversal_id UUID REFERENCES billing.payment_reversals(reversal_id) ON DELETE RESTRICT;
