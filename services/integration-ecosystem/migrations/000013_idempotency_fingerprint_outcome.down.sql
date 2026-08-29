DROP INDEX IF EXISTS integration.idx_integration_idempotency_keys_created_at;
DROP TABLE IF EXISTS integration.idempotency_keys;

COMMENT ON TABLE integration.idempotency IS
    'owner:integration-ecosystem | class:C | data_residency:required';
