-- Fraud & Risk — Rollback Migration
-- Service: fraud-risk | Domain 16

DROP INDEX IF EXISTS fraud.idx_idempotency_expiry;
DROP INDEX IF EXISTS fraud.idx_idempotency_tenant;
DROP TABLE IF EXISTS fraud.idempotency;

DROP INDEX IF EXISTS fraud.idx_fraud_outbox_pending;
DROP TABLE IF EXISTS fraud.outbox;

DROP INDEX IF EXISTS fraud.idx_fraud_rules_active;
DROP INDEX IF EXISTS fraud.idx_fraud_rules_tenant;
DROP TABLE IF EXISTS fraud.fraud_rules;

DROP INDEX IF EXISTS fraud.idx_risk_signals_tenant;
DROP INDEX IF EXISTS fraud.idx_risk_signals_case;
DROP TABLE IF EXISTS fraud.risk_signals;

DROP INDEX IF EXISTS fraud.idx_fraud_case_type;
DROP INDEX IF EXISTS fraud.idx_fraud_priority;
DROP INDEX IF EXISTS fraud.idx_fraud_severity;
DROP INDEX IF EXISTS fraud.idx_fraud_customer;
DROP INDEX IF EXISTS fraud.idx_fraud_tenant;
DROP TABLE IF EXISTS fraud.cases;

DROP SCHEMA IF EXISTS fraud;
