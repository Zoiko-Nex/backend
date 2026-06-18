-- Idempotency Store — safe retry pattern for mutating API calls.
-- Keyed by Idempotency-Key header, expires after 24 hours.

CREATE TABLE IF NOT EXISTS reporting.idempotency (
    idempotency_key VARCHAR(500) PRIMARY KEY,
    tenant_id       UUID        NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at      TIMESTAMPTZ NOT NULL
);

COMMENT ON TABLE reporting.idempotency IS
    'owner:reporting-regulatory | class:C | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_reporting_idempotency_expires ON reporting.idempotency (expires_at);
