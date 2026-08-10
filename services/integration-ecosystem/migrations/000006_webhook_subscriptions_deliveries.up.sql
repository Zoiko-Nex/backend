-- Integration Ecosystem — Outbound Webhook Delivery
-- Service: integration-ecosystem | Domain 18
--
-- Implements the "Webhook Delivery Service" named in v2.2 §4.18 and the
-- "webhooks" ownership line in the Gap Analysis pack §8. Subscription shape
-- follows the TMF688 Event Management hub/listener pattern (Gap pack Appendix C):
-- a consumer registers a callback URL plus an optional event-type filter and
-- receives a subscription id; events are POSTed to that callback.
--
-- Direction matters: this is ZoikoNex -> tenant. Inbound provider webhooks are a
-- different mechanism and live in the payments service (POST /v1/webhooks/{provider}).
--
-- Two tables, because delivery and its outcome have different lifecycles:
--   webhook_subscriptions — long-lived consumer registration
--   webhook_deliveries    — one row per (event, subscription), the attempt ledger
--
-- Secrets: HMAC signing is symmetric, so unlike a password this secret CANNOT be
-- stored as a one-way hash — the dispatcher has to possess it to sign with it.
-- It is therefore sealed with AES-256-GCM under a key held outside the database
-- (WEBHOOK_SECRET_ENC_KEY, KMS-backed in production) and stored as ciphertext, so
-- a database dump on its own cannot forge a signature (P1-14, P0-7). The hash
-- column is kept alongside it only to compare a secret a tenant presents back to
-- us, without having to decrypt anything.

CREATE TABLE IF NOT EXISTS integration.webhook_subscriptions (
    subscription_id       UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID          NOT NULL,
    brand_id              UUID          NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)   NOT NULL DEFAULT 'us-east-1',
    -- TMF688 calls this the listener callback. HTTPS is enforced in the domain
    -- layer except for explicitly allowed dev hosts.
    callback_url          VARCHAR(1000) NOT NULL,
    -- Empty array = every event type. Otherwise exact event_type matches, e.g.
    -- {'billing.invoice.generated.v1','payment.capture.succeeded.v1'}.
    event_types           TEXT[]        NOT NULL DEFAULT '{}',
    description           VARCHAR(255),
    -- sha256(secret): lets us recognise a secret presented back to us without
    -- decrypting. Never used for signing — a hash cannot produce an HMAC.
    secret_hash           VARCHAR(64)   NOT NULL,
    -- AES-256-GCM sealed signing secret, base64. Key lives in the environment /
    -- KMS, never in this database.
    secret_ciphertext     TEXT          NOT NULL,
    secret_rotated_at     TIMESTAMPTZ,
    status                VARCHAR(30)   NOT NULL DEFAULT 'ACTIVE'
                              CHECK (status IN ('ACTIVE','PAUSED','DISABLED')),
    -- Consecutive delivery failures. The dispatcher auto-pauses a subscription
    -- once this crosses the configured threshold, so one tenant's dead endpoint
    -- stops generating unbounded work for everyone else.
    consecutive_failures  INT           NOT NULL DEFAULT 0,
    last_success_at       TIMESTAMPTZ,
    last_failure_at       TIMESTAMPTZ,
    last_failure_reason   VARCHAR(500),
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    version               INT           NOT NULL DEFAULT 1
);

COMMENT ON TABLE integration.webhook_subscriptions IS
    'owner:integration-ecosystem | class:B | data_residency:required';
COMMENT ON COLUMN integration.webhook_subscriptions.secret_hash IS
    'sha256 of the signing secret — comparison only, never signing.';
COMMENT ON COLUMN integration.webhook_subscriptions.secret_ciphertext IS
    'AES-256-GCM sealed signing secret. Decryption key is WEBHOOK_SECRET_ENC_KEY (KMS-backed in production), never stored in this database.';

CREATE INDEX IF NOT EXISTS idx_webhook_subscriptions_tenant
    ON integration.webhook_subscriptions (tenant_id, status);

CREATE TABLE IF NOT EXISTS integration.webhook_deliveries (
    delivery_id           UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    subscription_id       UUID          NOT NULL
                              REFERENCES integration.webhook_subscriptions(subscription_id) ON DELETE CASCADE,
    tenant_id             UUID          NOT NULL,
    data_residency_region VARCHAR(50)   NOT NULL DEFAULT 'us-east-1',
    -- Platform event envelope fields (Gap pack Appendix A). event_id is what the
    -- receiver dedupes on when our retry crosses their slow success (P1-4).
    event_id              VARCHAR(255)  NOT NULL,
    event_type            VARCHAR(255)  NOT NULL,
    payload_json          JSONB         NOT NULL,
    status                VARCHAR(30)   NOT NULL DEFAULT 'PENDING'
                              CHECK (status IN ('PENDING','IN_FLIGHT','DELIVERED','FAILED','DEAD_LETTERED')),
    attempts              INT           NOT NULL DEFAULT 0,
    max_attempts          INT           NOT NULL DEFAULT 6,
    -- Exponential backoff schedule; the dispatcher only claims rows that are due.
    next_attempt_at       TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    last_attempt_at       TIMESTAMPTZ,
    response_status       INT,
    -- Truncated. Enough for support to see "401 invalid signature" without
    -- storing whatever the receiver echoed back.
    response_summary      VARCHAR(500),
    dlq_id                UUID,
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    -- An event is delivered to a given subscription at most once. This is the
    -- backstop that makes fan-out itself idempotent: replaying the same event
    -- cannot create a second delivery row.
    CONSTRAINT uq_webhook_delivery_event UNIQUE (subscription_id, event_id)
);

COMMENT ON TABLE integration.webhook_deliveries IS
    'owner:integration-ecosystem | class:B | data_residency:required';

-- The dispatcher's hot path: due, not terminal, oldest first.
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_due
    ON integration.webhook_deliveries (next_attempt_at)
    WHERE status IN ('PENDING','FAILED');
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_tenant_time
    ON integration.webhook_deliveries (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_subscription
    ON integration.webhook_deliveries (subscription_id, created_at DESC);
