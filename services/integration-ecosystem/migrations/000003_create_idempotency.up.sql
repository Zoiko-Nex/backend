-- Idempotency Store — ADR-010 (transactional outbox / safe retry pattern)
-- Ensures POST mutations can be safely retried with the same Idempotency-Key
-- header without producing duplicate side effects.

CREATE TABLE IF NOT EXISTS integration.idempotency (
    idempotency_key VARCHAR(500) PRIMARY KEY,
    tenant_id       UUID        NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at      TIMESTAMPTZ NOT NULL
);

COMMENT ON TABLE integration.idempotency IS
    'owner:integration-ecosystem | class:C | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_integration_idempotency_expires ON integration.idempotency (expires_at);
