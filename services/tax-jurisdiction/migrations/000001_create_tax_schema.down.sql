-- Rollback Tax & Jurisdiction Engine primary schema.
DROP TABLE IF EXISTS tax.outbox;
DROP TABLE IF EXISTS tax.decisions;
DROP TABLE IF EXISTS tax.jurisdiction_policies;
DROP SCHEMA IF EXISTS tax;
