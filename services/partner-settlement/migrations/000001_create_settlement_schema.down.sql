-- Partner Settlement — Rollback Migration
-- Service: partner-settlement | Domain 11

DROP INDEX IF EXISTS settlement.idx_settlement_idempotency_expiry;
DROP INDEX IF EXISTS settlement.idx_settlement_idempotency_tenant;
DROP TABLE IF EXISTS settlement.idempotency;

DROP INDEX IF EXISTS settlement.idx_settlement_outbox_pending;
DROP TABLE IF EXISTS settlement.outbox;

DROP INDEX IF EXISTS settlement.idx_dispute_run;
DROP INDEX IF EXISTS settlement.idx_dispute_tenant;
DROP TABLE IF EXISTS settlement.settlement_disputes;

DROP INDEX IF EXISTS settlement.idx_run_status;
DROP INDEX IF EXISTS settlement.idx_run_partner;
DROP INDEX IF EXISTS settlement.idx_run_tenant;
DROP TABLE IF EXISTS settlement.settlement_runs;

DROP INDEX IF EXISTS settlement.idx_settlement_reversal;
DROP INDEX IF EXISTS settlement.idx_settlement_currency;
DROP INDEX IF EXISTS settlement.idx_settlement_status;
DROP INDEX IF EXISTS settlement.idx_settlement_type;
DROP INDEX IF EXISTS settlement.idx_settlement_partner;
DROP INDEX IF EXISTS settlement.idx_settlement_tenant;
DROP TABLE IF EXISTS settlement.partner_cost_lines;

DROP SCHEMA IF EXISTS settlement;
