-- Customer page (closure item 12): the customer's identity is checked before a
-- member of staff sees their lines, bills, payments and orders (47 CFR 64.2010).
CREATE TABLE IF NOT EXISTS customer.identity_checks (
    check_id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    customer_id            UUID         NOT NULL REFERENCES customer.customers(customer_id) ON DELETE RESTRICT,
    staff                  VARCHAR(255) NOT NULL,
    -- WITHOUT_CUSTOMER: no check was made; staff with that permission gave a reason.
    method                 VARCHAR(20)  NOT NULL CHECK (method IN ('EMAIL_CODE','LINE_PIN','WITHOUT_CUSTOMER')),
    status                 VARCHAR(10)  NOT NULL CHECK (status IN ('SENT','PASSED','FAILED','ENDED')),
    reason                 VARCHAR(200) NOT NULL DEFAULT '',
    code_hash              VARCHAR(255),
    code_expires_at        TIMESTAMP WITH TIME ZONE,
    wrong_tries            INT          NOT NULL DEFAULT 0,
    open_until             TIMESTAMP WITH TIME ZONE,
    evidence_id            VARCHAR(255),
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    correlation_id         VARCHAR(255),
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_identity_check_open CHECK (status <> 'PASSED' OR open_until IS NOT NULL),
    CONSTRAINT chk_identity_check_reason CHECK (method <> 'WITHOUT_CUSTOMER' OR reason <> '')
);
CREATE INDEX IF NOT EXISTS idx_identity_checks_customer ON customer.identity_checks (tenant_id, customer_id, created_at DESC);
COMMENT ON TABLE customer.identity_checks IS 'owner:customer-account | class:A | data_residency:required';

-- Each time a customer's page was shown: to whom, and after which check.
CREATE TABLE IF NOT EXISTS customer.record_views (
    view_id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    customer_id            UUID         NOT NULL,
    check_id               UUID         NOT NULL REFERENCES customer.identity_checks(check_id) ON DELETE RESTRICT,
    staff                  VARCHAR(255) NOT NULL,
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    correlation_id         VARCHAR(255),
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_record_views_customer ON customer.record_views (tenant_id, customer_id, created_at DESC);
COMMENT ON TABLE customer.record_views IS 'owner:customer-account | class:A | data_residency:required';
CREATE TRIGGER trg_record_views_fixed BEFORE UPDATE OR DELETE ON customer.record_views
    FOR EACH ROW EXECUTE FUNCTION customer.search_log_fixed();
CREATE TRIGGER trg_identity_checks_kept BEFORE DELETE ON customer.identity_checks
    FOR EACH ROW EXECUTE FUNCTION customer.search_log_fixed();

-- Who set the PIN: it does not count as a check made by the same person soon after.
ALTER TABLE customer.line_protections ADD COLUMN IF NOT EXISTS pin_set_by VARCHAR(255);

CREATE OR REPLACE FUNCTION customer.search_log_fixed() RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION '% is never changed or deleted', TG_TABLE_NAME;
END;
$$ LANGUAGE plpgsql;
