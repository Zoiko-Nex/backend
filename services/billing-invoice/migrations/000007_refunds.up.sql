-- Tenant refund policies and bill refunds (#61, backend #227), and the discount
-- month given back after a full refund with no service (#224).

-- One brand's refund terms. A version never changes: new terms are a new version
-- from a later date, and a bill keeps the version in force on its issue date.
CREATE TABLE IF NOT EXISTS billing.refund_policies (
    policy_id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    policy_version         INT          NOT NULL CHECK (policy_version > 0),
    effective_from         DATE         NOT NULL,
    rules                  JSONB        NOT NULL,
    disclosure             TEXT         NOT NULL CHECK (disclosure <> ''),
    terms_reference        TEXT         NOT NULL CHECK (terms_reference <> ''),
    second_person_required BOOLEAN      NOT NULL,
    published_by           VARCHAR(255) NOT NULL CHECK (published_by <> ''),
    reason                 TEXT         NOT NULL CHECK (reason <> ''),
    withdrawn_by           VARCHAR(255) NOT NULL DEFAULT '',
    withdrawn_reason       TEXT         NOT NULL DEFAULT '',
    withdrawn_at           TIMESTAMPTZ,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_id, brand_id, policy_version)
);
COMMENT ON TABLE billing.refund_policies IS 'owner:billing-invoice | class:A | data_residency:required';

CREATE OR REPLACE FUNCTION billing.refund_policy_immutable() RETURNS TRIGGER AS $$
BEGIN
    IF TG_OP = 'DELETE' OR OLD.withdrawn_at IS NOT NULL
        OR (to_jsonb(NEW) - 'withdrawn_by' - 'withdrawn_reason' - 'withdrawn_at')
            IS DISTINCT FROM (to_jsonb(OLD) - 'withdrawn_by' - 'withdrawn_reason' - 'withdrawn_at') THEN
        RAISE EXCEPTION 'refund policy % is published: publish a new version instead', OLD.policy_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER trg_refund_policy_immutable BEFORE UPDATE OR DELETE ON billing.refund_policies
    FOR EACH ROW EXECUTE FUNCTION billing.refund_policy_immutable();

-- One refund of one payment of a bill. Only PAID changes the bill.
CREATE TABLE IF NOT EXISTS billing.bill_refunds (
    bill_refund_id        UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    invoice_id            UUID         NOT NULL REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    invoice_number        VARCHAR(100) NOT NULL,
    payment_id            UUID         NOT NULL, -- payments' payment_intent_id
    subscription_id       UUID         REFERENCES billing.subscriptions(subscription_id) ON DELETE RESTRICT,
    reference             VARCHAR(255) NOT NULL, -- the request's Idempotency-Key
    refund_case           VARCHAR(30)  NOT NULL
                              CHECK (refund_case IN ('NO_SERVICE','PART_SERVICE','ACTIVATION_FAILED','CANCELLED','GUARANTEE','OTHER')),
    policy_id             UUID         REFERENCES billing.refund_policies(policy_id) ON DELETE RESTRICT,
    allowed_minor_units   BIGINT       NOT NULL CHECK (allowed_minor_units >= 0),
    amount_minor_units    BIGINT       NOT NULL CHECK (amount_minor_units > 0),
    currency_code         CHAR(3)      NOT NULL,
    service_ended_on      DATE,
    reason                TEXT         NOT NULL CHECK (reason <> ''),
    proof                 TEXT         NOT NULL DEFAULT '',
    exception_reason      TEXT         NOT NULL DEFAULT '',
    status                VARCHAR(20)  NOT NULL CHECK (status IN ('PENDING','APPROVED','PAID','FAILED','REJECTED')),
    status_note           TEXT         NOT NULL DEFAULT '',
    requested_by          VARCHAR(255) NOT NULL,
    decided_by            VARCHAR(255) NOT NULL DEFAULT '',
    decided_at            TIMESTAMPTZ,
    decision_note         TEXT         NOT NULL DEFAULT '',
    evidence_id           VARCHAR(255) NOT NULL DEFAULT '',
    credit_note_id        UUID         REFERENCES billing.credit_notes(credit_note_id) ON DELETE RESTRICT,
    paid_at               TIMESTAMPTZ,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK (status = 'PENDING' OR decided_by <> ''),
    CHECK (status NOT IN ('APPROVED','PAID','FAILED') OR evidence_id <> ''),
    CHECK (amount_minor_units <= allowed_minor_units OR exception_reason <> ''),
    CHECK (refund_case <> 'NO_SERVICE' OR proof <> ''),
    UNIQUE (tenant_id, reference)
);
COMMENT ON TABLE billing.bill_refunds IS 'owner:billing-invoice | class:A | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_bill_refunds_invoice ON billing.bill_refunds (tenant_id, invoice_id);
CREATE INDEX IF NOT EXISTS idx_bill_refunds_tenant ON billing.bill_refunds (tenant_id, created_at DESC);

ALTER TABLE billing.invoice_receipts ADD COLUMN IF NOT EXISTS payment_id UUID;
ALTER TABLE billing.invoice_receipts DROP CONSTRAINT IF EXISTS invoice_receipts_kind_check;
ALTER TABLE billing.invoice_receipts ADD CONSTRAINT invoice_receipts_kind_check CHECK (kind IN ('SETTLEMENT','WRITE_OFF','REFUND'));
ALTER TABLE billing.invoices DROP CONSTRAINT IF EXISTS invoices_payment_status_check;
ALTER TABLE billing.invoices ADD CONSTRAINT invoices_payment_status_check
    CHECK (payment_status IN ('UNPAID','PARTLY_PAID','PAID','WRITTEN_OFF','CREDITED','REFUNDED'));

-- A counted month is given back at most once.
ALTER TABLE billing.promotion_cycles
    ADD COLUMN IF NOT EXISTS restored_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS restored_by_refund_id UUID REFERENCES billing.bill_refunds(bill_refund_id) ON DELETE RESTRICT;
