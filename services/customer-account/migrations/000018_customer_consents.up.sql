-- What a customer agreed to, was given or said no to (closure item 13). Rows are
-- only added: the newest one of a topic is what counts now.
CREATE TABLE IF NOT EXISTS customer.consent_records (
    consent_id              UUID         PRIMARY KEY,
    tenant_id               UUID         NOT NULL,
    brand_id                UUID         NOT NULL,
    customer_id             UUID         NOT NULL REFERENCES customer.customers(customer_id) ON DELETE RESTRICT,
    topic                   VARCHAR(30)  NOT NULL CHECK (topic IN ('TERMS','PRIVACY_NOTICE','REFUND_POLICY','ACCEPTABLE_USE','MARKETING_EMAIL','MARKETING_TEXT','MARKETING_CALL')),
    action                  VARCHAR(10)  NOT NULL CHECK (action IN ('AGREED','GIVEN','REFUSED')),
    -- The document as the brand published it that day, and who sold.
    document_version        VARCHAR(500) NOT NULL DEFAULT '',
    document_url            VARCHAR(500) NOT NULL DEFAULT '',
    document_effective_from DATE,
    seller                  VARCHAR(500) NOT NULL DEFAULT '',
    how                     VARCHAR(20)  NOT NULL CHECK (how IN ('IN_PERSON','PHONE','PAPER','EMAIL')),
    -- Where the proof is kept, such as a form or recording number. No personal details.
    proof                   VARCHAR(200) NOT NULL DEFAULT '',
    evidence_id             VARCHAR(255) NOT NULL,
    data_residency_region   VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    correlation_id          VARCHAR(255),
    recorded_by             VARCHAR(255) NOT NULL,
    recorded_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_consent_document CHECK (
        (topic LIKE 'MARKETING%' AND action IN ('AGREED','REFUSED') AND document_version = '')
        OR (topic NOT LIKE 'MARKETING%' AND action IN ('AGREED','GIVEN') AND document_version <> '' AND document_url <> '' AND document_effective_from IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_consent_records_customer ON customer.consent_records (tenant_id, customer_id, recorded_at DESC);
COMMENT ON TABLE customer.consent_records IS 'owner:customer-account | class:A | data_residency:required';
CREATE TRIGGER trg_consent_records_fixed BEFORE UPDATE OR DELETE ON customer.consent_records
    FOR EACH ROW EXECUTE FUNCTION customer.search_log_fixed();
