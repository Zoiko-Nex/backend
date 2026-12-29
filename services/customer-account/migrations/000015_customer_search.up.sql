-- Customer search (closure item 11).
-- masked_name: the first letter of each name, such as "A*** B***", so staff can
-- tell customers apart. The name itself is in the personal data vault.
ALTER TABLE customer.parties ADD COLUMN IF NOT EXISTS masked_name VARCHAR(100);

-- Who searched, by what, and which customers they were shown. Never what was
-- typed: that is a personal detail.
CREATE TABLE IF NOT EXISTS customer.customer_searches (
    search_id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    searched_by            VARCHAR(255) NOT NULL,
    field                  VARCHAR(20)  NOT NULL,
    customer_ids           UUID[]       NOT NULL,
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    correlation_id         VARCHAR(255),
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_customer_searches_who ON customer.customer_searches (tenant_id, searched_by, created_at);
COMMENT ON TABLE customer.customer_searches IS 'owner:customer-account | class:A | data_residency:required';

CREATE OR REPLACE FUNCTION customer.search_log_fixed() RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'the customer search log is never changed or deleted';
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER trg_customer_searches_fixed BEFORE UPDATE OR DELETE ON customer.customer_searches
    FOR EACH ROW EXECUTE FUNCTION customer.search_log_fixed();
