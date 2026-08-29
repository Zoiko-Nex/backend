DROP INDEX IF EXISTS integration.idx_reconciliation_profiles_active;

ALTER TABLE integration.reconciliation_runs
    DROP CONSTRAINT IF EXISTS reconciliation_runs_status_check;

ALTER TABLE integration.reconciliation_runs
    ADD CONSTRAINT reconciliation_runs_status_check
    CHECK (status IN ('RUNNING','MATCHED','DISCREPANCY_FOUND','FAILED'));

ALTER TABLE integration.reconciliation_runs DROP COLUMN IF EXISTS error_message;
ALTER TABLE integration.reconciliation_runs DROP COLUMN IF EXISTS total_variance_minor_units;
ALTER TABLE integration.reconciliation_profiles DROP COLUMN IF EXISTS tolerance_minor_units;
