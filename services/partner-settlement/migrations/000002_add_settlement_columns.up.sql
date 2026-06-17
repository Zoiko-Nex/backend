-- Partner Settlement — Add missing columns for the updated state machine,
-- multi-currency FX tracking (ADR-005), jurisdiction policy (ADR-010),
-- and human-only approval (ADR-008).
--
-- Migration: 000002 (after 000001_create_settlement_schema)

-- ═══════════════════════════════════════════════════════════════════════════
-- 1. partner_cost_lines — add fx_rate_source
-- ═══════════════════════════════════════════════════════════════════════════

ALTER TABLE settlement.partner_cost_lines
    ADD COLUMN IF NOT EXISTS fx_rate_source VARCHAR(255);

-- ═══════════════════════════════════════════════════════════════════════════
-- 2. settlement_runs — new status values & columns
-- ═══════════════════════════════════════════════════════════════════════════

-- Drop the old CHECK constraint that only allowed the old statuses.
ALTER TABLE settlement.settlement_runs
    DROP CONSTRAINT IF EXISTS settlement_runs_status_check;

-- Add updated CHECK constraint with the full state machine.
ALTER TABLE settlement.settlement_runs
    ADD CONSTRAINT settlement_runs_status_check
        CHECK (status IN (
            'OPEN','CLOSED','STATEMENT_GENERATED','APPROVED',
            'PAYMENT_INITIATED','SETTLED','DISPUTED','ADJUSTMENT_PENDING'
        ));

-- Add new columns for the updated aggregate.
ALTER TABLE settlement.settlement_runs
    ADD COLUMN IF NOT EXISTS settlement_currency   CHAR(3);

ALTER TABLE settlement.settlement_runs
    ADD COLUMN IF NOT EXISTS fx_rate_id            VARCHAR(255);

ALTER TABLE settlement.settlement_runs
    ADD COLUMN IF NOT EXISTS fx_rate_source        VARCHAR(255);

ALTER TABLE settlement.settlement_runs
    ADD COLUMN IF NOT EXISTS fx_rate_snapshot      JSONB;

ALTER TABLE settlement.settlement_runs
    ADD COLUMN IF NOT EXISTS policy_version_id     VARCHAR(255);

ALTER TABLE settlement.settlement_runs
    ADD COLUMN IF NOT EXISTS approved_by           VARCHAR(255);

-- New state-transition timestamps.
ALTER TABLE settlement.settlement_runs
    ADD COLUMN IF NOT EXISTS closed_at              TIMESTAMPTZ;

ALTER TABLE settlement.settlement_runs
    ADD COLUMN IF NOT EXISTS statement_generated_at TIMESTAMPTZ;

ALTER TABLE settlement.settlement_runs
    ADD COLUMN IF NOT EXISTS payment_initiated_at   TIMESTAMPTZ;
