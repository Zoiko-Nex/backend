-- Tenant fees (#61, backend #227; ZN-CLO-61-DEC-001). No row is a fee that is off:
-- nothing is seeded, and no amount is assumed.

CREATE TABLE IF NOT EXISTS billing.fee_rules (
    fee_rule_id        UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          UUID         NOT NULL,
    brand_id           UUID         NOT NULL,
    fee_type           VARCHAR(30)  NOT NULL CHECK (fee_type IN ('ACTIVATION','SIM_CARD','STANDARD_DELIVERY','EXPRESS_DELIVERY',
                                        'LATE_PAYMENT','REACTIVATION','SIM_REPLACEMENT','RESTOCKING')),
    rule_version       INT          NOT NULL CHECK (rule_version > 0),
    kind               VARCHAR(20)  NOT NULL CHECK (kind IN ('CHARGE','PROMISED_FREE')),
    effective_from     DATE         NOT NULL,
    terms              JSONB        NOT NULL, -- amount, plans, wording and who signed it off
    status             VARCHAR(20)  NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT','REVIEW','PUBLISHED','SUSPENDED','RETIRED')),
    created_by         VARCHAR(255) NOT NULL CHECK (created_by <> ''),
    published_by       VARCHAR(255) NOT NULL DEFAULT '',
    published_at       TIMESTAMPTZ,
    retired_on         DATE,
    status_by          VARCHAR(255) NOT NULL DEFAULT '',
    status_reason      TEXT         NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK (status NOT IN ('PUBLISHED','SUSPENDED') OR published_by <> ''),
    CHECK (kind = 'CHARGE' OR status <> 'SUSPENDED'), -- a promise to customers cannot be switched off
    UNIQUE (tenant_id, brand_id, fee_type, rule_version)
);
COMMENT ON TABLE billing.fee_rules IS 'owner:billing-invoice | class:A | data_residency:required';

CREATE OR REPLACE FUNCTION billing.fee_rule_immutable() RETURNS TRIGGER AS $$
BEGIN
    IF TG_OP = 'DELETE' OR OLD.status = 'RETIRED'
        OR (OLD.published_at IS NOT NULL AND NEW.published_at IS DISTINCT FROM OLD.published_at)
        OR (NEW.tenant_id, NEW.brand_id, NEW.fee_type, NEW.rule_version, NEW.kind, NEW.effective_from, NEW.terms, NEW.created_by)
            IS DISTINCT FROM
           (OLD.tenant_id, OLD.brand_id, OLD.fee_type, OLD.rule_version, OLD.kind, OLD.effective_from, OLD.terms, OLD.created_by) THEN
        RAISE EXCEPTION 'the terms of fee rule % are fixed: write a new version instead', OLD.fee_rule_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER trg_fee_rule_immutable BEFORE UPDATE OR DELETE ON billing.fee_rules
    FOR EACH ROW EXECUTE FUNCTION billing.fee_rule_immutable();

-- One fee for one thing that happened. It goes on the account's next monthly bill.
CREATE TABLE IF NOT EXISTS billing.fee_charges (
    fee_charge_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,
    subscription_id       UUID         NOT NULL REFERENCES billing.subscriptions(subscription_id) ON DELETE RESTRICT,
    fee_rule_id           UUID         NOT NULL REFERENCES billing.fee_rules(fee_rule_id) ON DELETE RESTRICT,
    fee_type              VARCHAR(30)  NOT NULL,
    event_reference       VARCHAR(255) NOT NULL CHECK (event_reference <> ''),
    occurred_at           TIMESTAMPTZ  NOT NULL,
    late_invoice_id       UUID         REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    jurisdiction_code     VARCHAR(50)  NOT NULL,
    label                 VARCHAR(255) NOT NULL,
    tax_category          VARCHAR(100) NOT NULL,
    refundable            BOOLEAN      NOT NULL,
    base_minor_units      BIGINT       NOT NULL DEFAULT 0,
    amount_minor_units    BIGINT       NOT NULL CHECK (amount_minor_units > 0),
    tax_minor_units       BIGINT       NOT NULL DEFAULT 0 CHECK (tax_minor_units >= 0),
    currency_code         CHAR(3)      NOT NULL,
    status                VARCHAR(20)  NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','BILLED','WAIVED')),
    invoice_id            UUID         REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    evidence_id           VARCHAR(255) NOT NULL CHECK (evidence_id <> ''),
    waived_by             VARCHAR(255) NOT NULL DEFAULT '',
    waived_reason         TEXT         NOT NULL DEFAULT '',
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK ((status = 'BILLED') = (invoice_id IS NOT NULL)),
    CHECK (status <> 'WAIVED' OR (waived_by <> '' AND waived_reason <> '')),
    CHECK ((fee_type = 'LATE_PAYMENT') = (late_invoice_id IS NOT NULL)),
    UNIQUE (tenant_id, fee_type, event_reference)
);
COMMENT ON TABLE billing.fee_charges IS 'owner:billing-invoice | class:A | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_fee_charges_pending ON billing.fee_charges (tenant_id, account_id) WHERE status = 'PENDING';
CREATE INDEX IF NOT EXISTS idx_fee_charges_invoice ON billing.fee_charges (tenant_id, invoice_id);

ALTER TABLE billing.invoice_line_items DROP CONSTRAINT IF EXISTS invoice_line_items_line_kind_check;
ALTER TABLE billing.invoice_line_items ADD CONSTRAINT invoice_line_items_line_kind_check CHECK (line_kind IN ('CHARGE','PLAN','DISCOUNT','FEE'));
