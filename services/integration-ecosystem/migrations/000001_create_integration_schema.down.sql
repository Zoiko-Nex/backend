-- Integration Ecosystem — Rollback Primary Schema

DROP INDEX IF EXISTS integration.idx_dlq_tenant;
DROP INDEX IF EXISTS integration.idx_dlq_connector;
DROP TABLE IF EXISTS integration.dlq_records;

DROP INDEX IF EXISTS integration.idx_connectors_tenant;
DROP TABLE IF EXISTS integration.connectors;

DROP SCHEMA IF EXISTS integration;
