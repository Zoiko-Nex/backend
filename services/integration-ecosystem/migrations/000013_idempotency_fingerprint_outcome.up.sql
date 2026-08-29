-- Migration 000013: INT-API-009..013 — fingerprint + recorded outcome
--
-- integration.idempotency stored only (tenant_id, idempotency_key, expires_at).
-- INT-API-009 requires the key to bind to a canonical request fingerprint AND a
-- recorded outcome, which that shape cannot express:
--
--   INT-API-010  a genuine retry must return the prior outcome. With nothing
--                stored there was nothing to return, so a retry got 409.
--   INT-API-011  a key reused with a DIFFERENT payload must be a conflict, and
--                is never a legitimate replay. With no fingerprint the two cases
--                were indistinguishable.
--   INT-API-013  financially material operations need ≥30 days of retention;
--                the TTL was hard-coded to 24h for everything.
--
-- This matches payments.idempotency_keys so both sides of a provider call are
-- governed by one store shape (packages/platform/idempotency.Store).
--
-- EXPAND only. integration.idempotency is left in place and marked superseded;
-- it is dropped in a later contract migration once no deployed revision reads it.

CREATE TABLE IF NOT EXISTS integration.idempotency_keys (
    tenant_id       UUID        NOT NULL,
    idempotency_key TEXT        NOT NULL,
    -- INT-API-011: same key + different fingerprint is a hard conflict.
    fingerprint     TEXT        NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'LOCKED'
                      CHECK (status IN ('LOCKED', 'COMPLETED')),
    -- INT-API-010: the recorded outcome a replay is answered with.
    status_code     INT         NOT NULL DEFAULT 0,
    result          JSONB,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, idempotency_key)
);

COMMENT ON TABLE integration.idempotency_keys IS
    'owner:integration-ecosystem | class:C | data_residency:required | INT-API-009: (tenant, key) unique; fingerprint detects payload reuse; result is the recorded outcome a replay returns.';

COMMENT ON COLUMN integration.idempotency_keys.fingerprint IS
    'INT-API-011: SHA-256 over (method, path, body). A reused key with a different fingerprint is rejected 422, never replayed.';

CREATE INDEX IF NOT EXISTS idx_integration_idempotency_keys_created_at
    ON integration.idempotency_keys (created_at);

COMMENT ON TABLE integration.idempotency IS
    'SUPERSEDED by integration.idempotency_keys (migration 000013). No fingerprint and no recorded outcome, so it cannot satisfy INT-API-010/011. Retained for one release; do not add readers.';
