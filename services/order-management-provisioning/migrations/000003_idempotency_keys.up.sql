-- ZN-ADR: P1-4 Idempotency. Durable server-side idempotency store so a retried
-- mutating request (create order / add item / provisioning / add SIM)
-- returns the original response instead of producing a duplicate record.
--
-- The fingerprint binds a key to a specific request payload: replaying a key with
-- a different body is a conflict (422), never a silent replay.

CREATE TABLE IF NOT EXISTS ordering.idempotency_keys (
    tenant_id      UUID        NOT NULL,
    idempotency_key TEXT       NOT NULL,
    fingerprint    TEXT        NOT NULL,
    status         TEXT        NOT NULL DEFAULT 'LOCKED'
                     CHECK (status IN ('LOCKED', 'COMPLETED')),
    status_code    INT         NOT NULL DEFAULT 0,
    result         JSONB,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at   TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, idempotency_key)
);

COMMENT ON TABLE ordering.idempotency_keys IS
    'P1-4 server-side idempotency: (tenant_id, idempotency_key) unique; fingerprint detects payload reuse; result caches the original 2xx response.';

-- Sweep index for TTL-based cleanup of old completed keys (retention job).
CREATE INDEX IF NOT EXISTS idx_ordering_idempotency_created_at
    ON ordering.idempotency_keys (created_at);
