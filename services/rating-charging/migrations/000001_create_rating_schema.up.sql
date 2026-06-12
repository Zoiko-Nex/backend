-- Rating & Charging — Primary Schema
-- Service: rating-charging | Domain 7
-- ADR References: ZN-ADR-007, ZN-ADR-008, ZN-ADR-009, ZN-ADR-010, ZN-ADR-011
--
-- Two separate paths (ZN-ADR-008):
--   rating.balance_accounts     — prepaid balance (OCS)
--   rating.ocs_reservations     — prepaid reserve/debit cycle (OCS, Class A)
--   rating.rated_charges        — postpaid rated charge lines (Class A)
--   rating.bill_cycle_accumulations — postpaid accumulation per cycle (Class B)
--
-- All monetary amounts use BIGINT minor units (ZN-ADR-011). NEVER float.

CREATE SCHEMA IF NOT EXISTS rating;

-- ─── Balance Accounts (Prepaid OCS) — Class B ─────────────────────────────────

CREATE TABLE IF NOT EXISTS rating.balance_accounts (
    balance_account_id    UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50),

    subscriber_id         UUID         NOT NULL,
    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,
    product_id            UUID,

    -- ADR-011: exact money — integer minor units, never float
    balance_minor_units   BIGINT       NOT NULL DEFAULT 0,
    reserved_minor_units  BIGINT       NOT NULL DEFAULT 0,
    currency_code         CHAR(3)      NOT NULL,

    -- Quota/allowance (e.g. data bytes, voice seconds)
    allowance_type        VARCHAR(50),    -- 'DATA_BYTES','VOICE_SECONDS','SMS_UNITS'
    allowance_total       BIGINT          DEFAULT 0,
    allowance_used        BIGINT          DEFAULT 0,
    allowance_reserved    BIGINT          DEFAULT 0,

    status                VARCHAR(50)  NOT NULL DEFAULT 'ACTIVE'
                              CHECK (status IN ('ACTIVE','SUSPENDED','EXHAUSTED','EXPIRED','CLOSED')),
    effective_from        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    effective_to          TIMESTAMPTZ,

    version               INT          NOT NULL DEFAULT 1,
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    evidence_id           VARCHAR(255),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE rating.balance_accounts IS
    'owner:rating-charging | class:B | data_residency:required';

COMMENT ON COLUMN rating.balance_accounts.balance_minor_units IS
    'ADR-011: Available balance in integer minor units. NEVER float.';

COMMENT ON COLUMN rating.balance_accounts.reserved_minor_units IS
    'Amount currently locked by active OCS reservations. Available = balance - reserved.';

CREATE INDEX IF NOT EXISTS idx_balance_subscriber ON rating.balance_accounts (tenant_id, subscriber_id, status);
CREATE INDEX IF NOT EXISTS idx_balance_account    ON rating.balance_accounts (tenant_id, account_id, status);

-- ─── OCS Reservations (Prepaid) — Class A ─────────────────────────────────────
-- Reservation records are Class A: once DEBITED or REFUND_ISSUED, immutable.

CREATE TABLE IF NOT EXISTS rating.ocs_reservations (
    reservation_id        UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50),

    balance_account_id    UUID         NOT NULL,
    subscriber_id         UUID         NOT NULL,
    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,
    product_id            UUID,
    catalog_version_id    VARCHAR(100) NOT NULL DEFAULT '',

    -- ADR-011: exact money
    reserved_minor_units  BIGINT       NOT NULL,
    debited_minor_units   BIGINT,          -- final debit (may differ from reservation)
    currency_code         CHAR(3)      NOT NULL,
    rounding_policy_id    VARCHAR(100) NOT NULL DEFAULT 'HALF_UP',

    -- Allowance reservation (quota-based)
    reserved_allowance    BIGINT,
    used_allowance        BIGINT,
    allowance_type        VARCHAR(50),

    -- State machine: ZN-ADR-008 OCSReservation
    status                VARCHAR(50)  NOT NULL DEFAULT 'REQUESTED'
                              CHECK (status IN ('REQUESTED','RESERVED','AUTHORISED','DEBITED','REFUND_ISSUED','REJECTED','TIMED_OUT')),

    -- Idempotency (ZN-ADR-010 / AI Build Contract)
    idempotency_key       VARCHAR(255) NOT NULL,

    -- Timing
    reserved_at           TIMESTAMPTZ,
    expires_at            TIMESTAMPTZ,     -- reservation auto-released after this
    debited_at            TIMESTAMPTZ,
    refunded_at           TIMESTAMPTZ,

    -- Class A extensions
    immutable_after_status VARCHAR(50) DEFAULT 'DEBITED',
    policy_version_id     VARCHAR(100),
    evidence_id           VARCHAR(255),

    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    trace_id              VARCHAR(255),
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE rating.ocs_reservations IS
    'owner:rating-charging | class:A | data_residency:required';

COMMENT ON COLUMN rating.ocs_reservations.idempotency_key IS
    'Client-supplied key. Duplicate reservation requests with same key return existing reservation.';

CREATE UNIQUE INDEX IF NOT EXISTS idx_ocs_idempotency ON rating.ocs_reservations (tenant_id, idempotency_key);
CREATE INDEX        IF NOT EXISTS idx_ocs_subscriber  ON rating.ocs_reservations (tenant_id, subscriber_id, status);
CREATE INDEX        IF NOT EXISTS idx_ocs_expires     ON rating.ocs_reservations (expires_at) WHERE status = 'RESERVED';

-- ─── Rated Charges (Postpaid) — Class A ───────────────────────────────────────
-- Each postpaid usage event produces one rated charge line. Append-only.

CREATE TABLE IF NOT EXISTS rating.rated_charges (
    rated_charge_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50)  NOT NULL DEFAULT '',

    -- Source chain
    normalised_usage_id   UUID         NOT NULL,
    raw_record_id         UUID         NOT NULL,
    subscriber_id         UUID         NOT NULL,
    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,
    product_id            UUID         NOT NULL,
    catalog_version_id    VARCHAR(100) NOT NULL,  -- MUST be the version at usage_occurred_at
    rating_rule_version_id VARCHAR(100),

    -- Rated amount — ADR-011: exact money
    amount_minor_units    BIGINT       NOT NULL,
    currency_code         CHAR(3)      NOT NULL,
    rounding_policy_id    VARCHAR(100) NOT NULL DEFAULT 'HALF_UP',
    net_amount_minor_units  BIGINT,
    tax_amount_minor_units  BIGINT,
    gross_amount_minor_units BIGINT,

    -- Usage classification
    usage_type            VARCHAR(50)  NOT NULL,
    quantity              NUMERIC(18,4) NOT NULL DEFAULT 0,
    quantity_unit         VARCHAR(20)  NOT NULL DEFAULT 'BYTES',

    -- Tax category (tax calculation is Billing's job — we store the category)
    tax_category          VARCHAR(100),

    -- Partner cost reference
    partner_cost_reference VARCHAR(255),

    -- Timing
    usage_occurred_at     TIMESTAMPTZ  NOT NULL,
    rated_at              TIMESTAMPTZ  NOT NULL DEFAULT NOW(),

    -- Bill cycle association (set when accumulation occurs)
    bill_cycle_id         UUID,
    bill_cycle_accumulation_id UUID,

    -- Class A
    immutable_after_status VARCHAR(50) DEFAULT 'RATED',
    policy_version_id     VARCHAR(100),
    evidence_id           VARCHAR(255) NOT NULL DEFAULT '',

    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    trace_id              VARCHAR(255),
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE rating.rated_charges IS
    'owner:rating-charging | class:A | data_residency:required';

COMMENT ON COLUMN rating.rated_charges.catalog_version_id IS
    'ZN-ADR-008: MUST reference the catalog version active at usage_occurred_at. Never the current catalog version.';

COMMENT ON COLUMN rating.rated_charges.evidence_id IS
    'Required before outbox event is written. Empty string until evidence is recorded.';

CREATE INDEX IF NOT EXISTS idx_rated_subscriber ON rating.rated_charges (tenant_id, subscriber_id, usage_occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_rated_account    ON rating.rated_charges (tenant_id, account_id, usage_occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_rated_bill_cycle ON rating.rated_charges (tenant_id, bill_cycle_id);
CREATE INDEX IF NOT EXISTS idx_rated_normalised ON rating.rated_charges (normalised_usage_id);

-- ─── Bill Cycle Accumulations (Postpaid) — Class B ────────────────────────────

CREATE TABLE IF NOT EXISTS rating.bill_cycle_accumulations (
    accumulation_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,
    bill_cycle_id         UUID         NOT NULL,

    -- ADR-011: accumulated totals in minor units
    total_amount_minor_units BIGINT    NOT NULL DEFAULT 0,
    currency_code            CHAR(3)   NOT NULL,
    charge_count             INT       NOT NULL DEFAULT 0,

    status                VARCHAR(50)  NOT NULL DEFAULT 'OPEN'
                              CHECK (status IN ('OPEN','CLOSED','BILLED')),
    cycle_start_at        TIMESTAMPTZ  NOT NULL,
    cycle_end_at          TIMESTAMPTZ,
    closed_at             TIMESTAMPTZ,

    version               INT          NOT NULL DEFAULT 1,
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE rating.bill_cycle_accumulations IS
    'owner:rating-charging | class:B | data_residency:required';

CREATE UNIQUE INDEX IF NOT EXISTS idx_accumulation_cycle_account ON rating.bill_cycle_accumulations (tenant_id, bill_cycle_id, account_id);
CREATE INDEX        IF NOT EXISTS idx_accumulation_account       ON rating.bill_cycle_accumulations (tenant_id, account_id, status);

-- ─── Outbox ───────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS rating.outbox (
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

COMMENT ON TABLE rating.outbox IS
    'owner:rating-charging | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_rating_outbox_pending ON rating.outbox (created_at ASC) WHERE status = 'PENDING';
