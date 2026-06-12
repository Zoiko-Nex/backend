-- Partner Settlement — Primary Schema
-- Service: partner-settlement | Domain 11

CREATE SCHEMA IF NOT EXISTS settlement;

CREATE TABLE IF NOT EXISTS settlement.partner_cost_lines (
    cost_line_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    partner_id            UUID         NOT NULL,
    partner_name          VARCHAR(255) NOT NULL,
    rated_charge_id       UUID,
    settlement_type       VARCHAR(50)  NOT NULL CHECK (settlement_type IN ('WHOLESALE_COST','REVENUE_SHARE','COMMISSION','CARRIER_COST','ILD_COST','DEVICE_PROTECTION')),
    -- ADR-011: exact money
    cost_amount_minor_units    BIGINT  NOT NULL,
    revenue_amount_minor_units BIGINT,
    share_percentage      NUMERIC(7,4),
    currency_code         CHAR(3)      NOT NULL,
    rounding_policy_id    VARCHAR(100) NOT NULL DEFAULT 'HALF_UP',
    settlement_period     VARCHAR(20),
    evidence_id           VARCHAR(255),
    correlation_id        VARCHAR(255),
    recorded_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version               INT          NOT NULL DEFAULT 1
);

COMMENT ON TABLE settlement.partner_cost_lines IS
    'owner:partner-settlement | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_settlement_tenant  ON settlement.partner_cost_lines (tenant_id, recorded_at DESC);
CREATE INDEX IF NOT EXISTS idx_settlement_partner ON settlement.partner_cost_lines (partner_id, recorded_at DESC);

CREATE TABLE IF NOT EXISTS settlement.outbox (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(), aggregate_type VARCHAR(100) NOT NULL,
    aggregate_id UUID NOT NULL, event_type VARCHAR(255) NOT NULL, payload_json JSONB NOT NULL,
    status VARCHAR(50) NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','PROCESSED','FAILED')),
    retry_count INT NOT NULL DEFAULT 0, last_error TEXT, schema_version VARCHAR(20) NOT NULL DEFAULT 'v1',
    tenant_id UUID, brand_id UUID, processed_at TIMESTAMPTZ, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE settlement.outbox IS 'owner:partner-settlement | class:B | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_settlement_outbox_pending ON settlement.outbox (created_at ASC) WHERE status = 'PENDING';
