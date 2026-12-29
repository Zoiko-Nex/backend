-- A record of a line separation request may be kept beyond 90 days once a
-- legitimate law enforcement request is received (47 CFR 64.6401(d)(2)). The
-- rule sets no end, so an end date is always recorded and nothing is kept
-- without one. retention_ref is an opaque reference, never personal data.
ALTER TABLE customer.safe_connections_cases
    ADD COLUMN IF NOT EXISTS retain_until  TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS retention_ref VARCHAR(64);
ALTER TABLE customer.safe_connections_cases
    DROP CONSTRAINT IF EXISTS chk_sc_case_retention;
ALTER TABLE customer.safe_connections_cases
    ADD CONSTRAINT chk_sc_case_retention
    CHECK ((retain_until IS NULL) = (retention_ref IS NULL) AND (retain_until IS NULL OR retain_until > dispose_after));

-- Closed cases whose detail is still held, listed by when it goes.
CREATE INDEX IF NOT EXISTS idx_sc_cases_closed
    ON customer.safe_connections_cases (tenant_id, dispose_after)
    WHERE closed_at IS NOT NULL AND disposed_at IS NULL AND deleted_at IS NULL;
