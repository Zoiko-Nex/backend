-- Partner Settlement — Revert 000002_add_settlement_columns

-- ═══════════════════════════════════════════════════════════════════════════
-- 1. settlement_runs — drop new columns & revert status constraint
-- ═══════════════════════════════════════════════════════════════════════════

ALTER TABLE settlement.settlement_runs
    DROP CONSTRAINT IF EXISTS settlement_runs_status_check;

ALTER TABLE settlement.settlement_runs
    ADD CONSTRAINT settlement_runs_status_check
        CHECK (status IN ('DRAFT','CALCULATED','UNDER_REVIEW','APPROVED','SETTLED','DISPUTED'));

ALTER TABLE settlement.settlement_runs
    DROP COLUMN IF EXISTS settlement_currency;

ALTER TABLE settlement.settlement_runs
    DROP COLUMN IF EXISTS fx_rate_id;

ALTER TABLE settlement.settlement_runs
    DROP COLUMN IF EXISTS fx_rate_source;

ALTER TABLE settlement.settlement_runs
    DROP COLUMN IF EXISTS fx_rate_snapshot;

ALTER TABLE settlement.settlement_runs
    DROP COLUMN IF EXISTS policy_version_id;

ALTER TABLE settlement.settlement_runs
    DROP COLUMN IF EXISTS approved_by;

ALTER TABLE settlement.settlement_runs
    DROP COLUMN IF EXISTS closed_at;

ALTER TABLE settlement.settlement_runs
    DROP COLUMN IF EXISTS statement_generated_at;

ALTER TABLE settlement.settlement_runs
    DROP COLUMN IF EXISTS payment_initiated_at;

-- ═══════════════════════════════════════════════════════════════════════════
-- 2. partner_cost_lines — drop fx_rate_source
-- ═══════════════════════════════════════════════════════════════════════════

ALTER TABLE settlement.partner_cost_lines
    DROP COLUMN IF EXISTS fx_rate_source;
