DROP INDEX IF EXISTS customer.idx_sc_cases_closed;
ALTER TABLE customer.safe_connections_cases
    DROP CONSTRAINT IF EXISTS chk_sc_case_retention,
    DROP COLUMN IF EXISTS retention_ref,
    DROP COLUMN IF EXISTS retain_until;
