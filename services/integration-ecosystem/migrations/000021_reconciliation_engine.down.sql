DROP INDEX IF EXISTS integration.idx_reconciliation_exceptions_run;
DROP INDEX IF EXISTS integration.idx_reconciliation_exceptions_open;
DROP INDEX IF EXISTS integration.uq_reconciliation_exception_open;
DROP TABLE IF EXISTS integration.reconciliation_exceptions;

ALTER TABLE integration.reconciliation_runs
    DROP CONSTRAINT IF EXISTS ck_matched_requires_full_coverage;

-- Any run recorded under the status this migration introduced has to land
-- somewhere the old constraint accepts. INCOMPLETE_COVERAGE means the comparison
-- did not answer the profile's question, so FAILED is the closest honest fit in
-- the old vocabulary — not MATCHED, which would assert the opposite.
UPDATE integration.reconciliation_runs
   SET status = 'FAILED'
 WHERE status = 'INCOMPLETE_COVERAGE';

ALTER TABLE integration.reconciliation_runs
    DROP CONSTRAINT IF EXISTS reconciliation_runs_status_check;

ALTER TABLE integration.reconciliation_runs
    ADD CONSTRAINT reconciliation_runs_status_check
    CHECK (status IN ('RUNNING','MATCHED','DISCREPANCY_FOUND','FAILED','ENGINE_UNAVAILABLE'));

ALTER TABLE integration.reconciliation_runs DROP COLUMN IF EXISTS legs_compared;
ALTER TABLE integration.reconciliation_runs DROP COLUMN IF EXISTS legs_expected;
