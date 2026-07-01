-- ZN-ADR: P1-4 Idempotency. Durable server-side idempotency store so a retried
-- mutating payment request (create intent / authorise / capture / void / refund /
-- record settlement) returns the original response instead of moving money twice.
--
-- The fingerprint binds a key to a specific request payload: replaying a key with
-- a different body is a conflict (422), never a silent replay.

CREATE TABLE IF NOT EXISTS payments.idempotency_keys (
    tenant_id       UUID        NOT NULL,
    idempotency_key TEXT        NOT NULL,
    fingerprint     TEXT        NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'LOCKED'
                      CHECK (status IN ('LOCKED', 'COMPLETED')),
    status_code     INT         NOT NULL DEFAULT 0,
    result          JSONB,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, idempotency_key)
);

COMMENT ON TABLE payments.idempotency_keys IS
    'P1-4 server-side idempotency: (tenant_id, idempotency_key) unique; fingerprint detects payload reuse; result caches the original 2xx response.';

CREATE INDEX IF NOT EXISTS idx_payments_idempotency_created_at
    ON payments.idempotency_keys (created_at);
