-- Revenue Assurance — Rollback Migration
-- Service: revenue-assurance | Domain 14

DROP INDEX IF EXISTS assurance.idx_assurance_idempotency_expiry;
DROP INDEX IF EXISTS assurance.idx_assurance_idempotency_tenant;
DROP TABLE IF EXISTS assurance.idempotency;

DROP INDEX IF EXISTS assurance.idx_assurance_outbox_pending;
DROP TABLE IF EXISTS assurance.outbox;

DROP INDEX IF EXISTS assurance.idx_assurance_rules_active;
DROP INDEX IF EXISTS assurance.idx_assurance_rules_tenant;
DROP TABLE IF EXISTS assurance.assurance_rules;

DROP INDEX IF EXISTS assurance.idx_leakage_currency;
DROP INDEX IF EXISTS assurance.idx_leakage_type;
DROP INDEX IF EXISTS assurance.idx_leakage_severity;
DROP INDEX IF EXISTS assurance.idx_leakage_run;
DROP INDEX IF EXISTS assurance.idx_leakage_tenant;
DROP TABLE IF EXISTS assurance.leakage_cases;

DROP INDEX IF EXISTS assurance.idx_reconciliation_type;
DROP INDEX IF EXISTS assurance.idx_reconciliation_status;
DROP INDEX IF EXISTS assurance.idx_reconciliation_tenant;
DROP TABLE IF EXISTS assurance.reconciliation_runs;

DROP SCHEMA IF EXISTS assurance;
