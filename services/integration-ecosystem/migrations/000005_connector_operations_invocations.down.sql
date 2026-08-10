DROP INDEX IF EXISTS integration.idx_connector_invocations_correlation;
DROP INDEX IF EXISTS integration.idx_connector_invocations_connector;
DROP INDEX IF EXISTS integration.idx_connector_invocations_tenant_time;
DROP TABLE IF EXISTS integration.connector_invocations;

DROP INDEX IF EXISTS integration.idx_connector_operations_tenant;
DROP TABLE IF EXISTS integration.connector_operations;
