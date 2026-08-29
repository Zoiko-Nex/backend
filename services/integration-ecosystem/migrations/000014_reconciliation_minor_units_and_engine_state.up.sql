-- Migration 000014: §28 reconciliation — integer minor units and an honest
-- "no engine" state.
--
-- Two problems.
--
-- 1. INT-MON-001 prohibits binary floating point for authoritative monetary
--    values, and the scheduler carried total_variance as a Go float64. The
--    columns here are NUMERIC(18,4), which is fine, but the Go structs that read
--    them declare int64 — so a tolerance of 0.5000 fails the scan outright.
--    Adding explicit minor-unit columns settles it in the direction the standard
--    asks for: integer minor units carried alongside an ISO 4217 code.
--
--    The NUMERIC columns are left in place and marked superseded rather than
--    converted. Converting would need a decimals-per-currency assumption at
--    migration time, and INT-MON-002 prohibits exactly that ("uniform
--    two-decimal assumptions are prohibited"). Nothing has ever written to these
--    tables — no writer existed — so there is no data to carry across.
--
-- 2. reconciliation_runs.status had no way to say "this profile is due and no
--    engine is configured to reconcile it". The scheduler filled that gap by
--    reporting MATCHED with fabricated counts. INT-REC-003 wants an exception
--    with an owner; ENGINE_UNAVAILABLE is that exception.

ALTER TABLE integration.reconciliation_profiles
    ADD COLUMN IF NOT EXISTS tolerance_minor_units BIGINT NOT NULL DEFAULT 0;

COMMENT ON COLUMN integration.reconciliation_profiles.tolerance_minor_units IS
    'INT-MON-001: integer minor units in the profile currency. Supersedes tolerance_amount.';

COMMENT ON COLUMN integration.reconciliation_profiles.tolerance_amount IS
    'SUPERSEDED by tolerance_minor_units (000014). NUMERIC read into an int64 field; do not add readers.';

ALTER TABLE integration.reconciliation_runs
    ADD COLUMN IF NOT EXISTS total_variance_minor_units BIGINT NOT NULL DEFAULT 0;

ALTER TABLE integration.reconciliation_runs
    ADD COLUMN IF NOT EXISTS error_message TEXT;

COMMENT ON COLUMN integration.reconciliation_runs.total_variance_minor_units IS
    'INT-MON-001: integer minor units in the run currency. Supersedes total_variance.';

COMMENT ON COLUMN integration.reconciliation_runs.total_variance IS
    'SUPERSEDED by total_variance_minor_units (000014). Do not add readers.';

COMMENT ON COLUMN integration.reconciliation_runs.error_message IS
    'INT-REC-003: why a run did not produce a comparison. Carried on FAILED and ENGINE_UNAVAILABLE.';

-- ENGINE_UNAVAILABLE: the profile was due and nothing was configured to
-- reconcile it. Recorded and escalated, never reported as a match.
ALTER TABLE integration.reconciliation_runs
    DROP CONSTRAINT IF EXISTS reconciliation_runs_status_check;

ALTER TABLE integration.reconciliation_runs
    ADD CONSTRAINT reconciliation_runs_status_check
    CHECK (status IN ('RUNNING','MATCHED','DISCREPANCY_FOUND','FAILED','ENGINE_UNAVAILABLE'));

CREATE INDEX IF NOT EXISTS idx_reconciliation_profiles_active
    ON integration.reconciliation_profiles (is_active, tenant_id);
