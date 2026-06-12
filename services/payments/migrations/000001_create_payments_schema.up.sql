-- Payments — Primary Schema
-- Service: payments | Domain 10
-- ADR References: ZN-ADR-007, ZN-ADR-009, ZN-ADR-010, ZN-ADR-011
--
-- PCI boundary: NO raw card data stored here. Only tokenised references.
-- Payment intents and events are Class A once CAPTURED/SETTLED.

CREATE SCHEMA IF NOT EXISTS payments;

-- ─── Payment Intents — Class A ────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS payments.payment_intents (
    payment_intent_id     UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50),

    invoice_id            UUID,             -- the invoice being paid (if applicable)
    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,

    -- Payment rail
    payment_rail          VARCHAR(50)  NOT NULL
                              CHECK (payment_rail IN ('CARD','ACH','DIRECT_DEBIT','MOBILE_MONEY','WALLET','WIRE','MANUAL')),
    provider_name         VARCHAR(100) NOT NULL,  -- 'STRIPE','ADYEN','MTN_MOMO','PAYPAL', etc.

    -- State machine: ZN-ADR-008 Payment states
    status                VARCHAR(50)  NOT NULL DEFAULT 'CREATED'
                              CHECK (status IN ('CREATED','AUTHORISED','CAPTURED','SETTLED','REFUNDED','FAILED','VOIDED')),

    -- ADR-011: exact money — NO float
    amount_minor_units    BIGINT       NOT NULL,
    currency_code         CHAR(3)      NOT NULL,
    settled_amount_minor_units BIGINT,
    settled_currency_code CHAR(3),

    -- FX snapshot (if settlement currency differs from billing currency)
    fx_rate_id            VARCHAR(255),
    fx_rate_source        VARCHAR(100),
    fx_rate_timestamp     TIMESTAMPTZ,
    fx_base_currency      CHAR(3),
    fx_target_currency    CHAR(3),
    fx_rate_value         NUMERIC(24,10),

    -- PCI: tokenised reference only — NO raw card numbers
    payment_method_token  VARCHAR(500),   -- provider-issued token (e.g. Stripe pm_xxx)
    provider_payment_id   VARCHAR(500),   -- provider's payment/charge ID

    -- Idempotency
    idempotency_key       VARCHAR(255)  NOT NULL,

    -- Class A
    immutable_after_status VARCHAR(50) DEFAULT 'CAPTURED',
    evidence_id           VARCHAR(255),
    ledger_entry_id       VARCHAR(255),

    -- Timing
    authorised_at         TIMESTAMPTZ,
    captured_at           TIMESTAMPTZ,
    settled_at            TIMESTAMPTZ,
    failed_at             TIMESTAMPTZ,
    failure_reason        TEXT,

    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    trace_id              VARCHAR(255),
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE payments.payment_intents IS
    'owner:payments | class:A | data_residency:required';

COMMENT ON COLUMN payments.payment_intents.payment_method_token IS
    'PCI boundary: tokenised reference only. Raw card data NEVER stored. ZN-ADR-011/PCI-DSS.';

CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_idempotency ON payments.payment_intents (tenant_id, idempotency_key);
CREATE INDEX        IF NOT EXISTS idx_payment_invoice     ON payments.payment_intents (invoice_id);
CREATE INDEX        IF NOT EXISTS idx_payment_account     ON payments.payment_intents (tenant_id, account_id, status);

-- ─── Payment Events — Class A ─────────────────────────────────────────────────
-- Append-only log of all payment state transitions and webhook events.

CREATE TABLE IF NOT EXISTS payments.payment_events (
    event_id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_intent_id     UUID         NOT NULL REFERENCES payments.payment_intents(payment_intent_id),
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    event_type            VARCHAR(100) NOT NULL,  -- 'AUTHORISATION','CAPTURE','SETTLEMENT','REFUND','CHARGEBACK','WEBHOOK'
    from_status           VARCHAR(50),
    to_status             VARCHAR(50),
    provider_event_id     VARCHAR(500),
    provider_event_data   JSONB,

    -- ADR-011: amount in minor units for this event
    event_amount_minor_units BIGINT,
    currency_code         CHAR(3),

    evidence_id           VARCHAR(255),
    correlation_id        VARCHAR(255),
    occurred_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE payments.payment_events IS
    'owner:payments | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_payment_events_intent ON payments.payment_events (payment_intent_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_payment_events_tenant ON payments.payment_events (tenant_id, occurred_at DESC);

-- ─── Refunds — Class A ────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS payments.refunds (
    refund_id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_intent_id     UUID         NOT NULL REFERENCES payments.payment_intents(payment_intent_id),
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    -- ADR-011: exact money
    refund_amount_minor_units BIGINT   NOT NULL,
    currency_code         CHAR(3)      NOT NULL,

    reason_code           VARCHAR(100) NOT NULL,
    reason_description    TEXT,
    provider_refund_id    VARCHAR(500),

    status                VARCHAR(50)  NOT NULL DEFAULT 'PENDING'
                              CHECK (status IN ('PENDING','PROCESSING','COMPLETED','FAILED')),

    idempotency_key       VARCHAR(255) NOT NULL,
    evidence_id           VARCHAR(255),
    credit_note_id        VARCHAR(255),  -- reference to billing.credit_notes if applicable

    correlation_id        VARCHAR(255),
    requested_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    completed_at          TIMESTAMPTZ,
    version               INT          NOT NULL DEFAULT 1
);

COMMENT ON TABLE payments.refunds IS
    'owner:payments | class:A | data_residency:required';

CREATE UNIQUE INDEX IF NOT EXISTS idx_refund_idempotency ON payments.refunds (tenant_id, idempotency_key);
CREATE INDEX        IF NOT EXISTS idx_refund_intent      ON payments.refunds (payment_intent_id);

-- ─── Settlement Records — Class A ─────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS payments.settlement_records (
    settlement_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_intent_id     UUID         NOT NULL REFERENCES payments.payment_intents(payment_intent_id),
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    provider_name         VARCHAR(100) NOT NULL,
    settlement_batch_id   VARCHAR(255),
    settlement_file_ref   VARCHAR(500),

    -- ADR-011: exact money
    gross_amount_minor_units  BIGINT   NOT NULL,
    fee_amount_minor_units    BIGINT   NOT NULL DEFAULT 0,
    net_amount_minor_units    BIGINT   NOT NULL,
    currency_code         CHAR(3)      NOT NULL,

    settled_at            TIMESTAMPTZ  NOT NULL,
    evidence_id           VARCHAR(255),
    correlation_id        VARCHAR(255)
);

COMMENT ON TABLE payments.settlement_records IS
    'owner:payments | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_settlement_intent ON payments.settlement_records (payment_intent_id);
CREATE INDEX IF NOT EXISTS idx_settlement_batch  ON payments.settlement_records (tenant_id, settlement_batch_id);

-- ─── Outbox ───────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS payments.outbox (
    id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type  VARCHAR(100) NOT NULL,
    aggregate_id    UUID         NOT NULL,
    event_type      VARCHAR(255) NOT NULL,
    payload_json    JSONB        NOT NULL,
    status          VARCHAR(50)  NOT NULL DEFAULT 'PENDING'
                        CHECK (status IN ('PENDING','PROCESSED','FAILED')),
    retry_count     INT          NOT NULL DEFAULT 0,
    last_error      TEXT,
    schema_version  VARCHAR(20)  NOT NULL DEFAULT 'v1',
    tenant_id       UUID,
    brand_id        UUID,
    processed_at    TIMESTAMPTZ,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE payments.outbox IS
    'owner:payments | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_payments_outbox_pending ON payments.outbox (created_at ASC) WHERE status = 'PENDING';
