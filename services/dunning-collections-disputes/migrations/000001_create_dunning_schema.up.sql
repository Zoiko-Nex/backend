-- Dunning, Collections & Disputes — Primary Schema
-- Service: dunning-collections-disputes | Domain 15

CREATE SCHEMA IF NOT EXISTS dunning;

CREATE TABLE IF NOT EXISTS dunning.cases (
    dunning_case_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50),
    account_id            UUID         NOT NULL,
    customer_id           UUID         NOT NULL,
    invoice_id            UUID         NOT NULL,
    case_type             VARCHAR(50)  NOT NULL CHECK (case_type IN ('DUNNING','DISPUTE','COLLECTION','WRITE_OFF')),
    status                VARCHAR(50)  NOT NULL DEFAULT 'OPEN'
                              CHECK (status IN ('OPEN','NOTICE_SENT','ESCALATED','RESOLVED','WRITTEN_OFF','CLOSED')),
    -- ADR-011: exact money
    outstanding_amount_minor_units BIGINT NOT NULL,
    currency_code         CHAR(3)      NOT NULL,
    dispute_reason        TEXT,
    resolution_notes      TEXT,
    evidence_id           VARCHAR(255),
    correlation_id        VARCHAR(255),
    opened_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    resolved_at           TIMESTAMPTZ,
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE dunning.cases IS
    'owner:dunning-collections-disputes | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_dunning_tenant   ON dunning.cases (tenant_id, status, opened_at DESC);
CREATE INDEX IF NOT EXISTS idx_dunning_account  ON dunning.cases (tenant_id, account_id, status);
CREATE INDEX IF NOT EXISTS idx_dunning_invoice  ON dunning.cases (invoice_id);

CREATE TABLE IF NOT EXISTS dunning.outbox (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(), aggregate_type VARCHAR(100) NOT NULL,
    aggregate_id UUID NOT NULL, event_type VARCHAR(255) NOT NULL, payload_json JSONB NOT NULL,
    status VARCHAR(50) NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','PROCESSED','FAILED')),
    retry_count INT NOT NULL DEFAULT 0, last_error TEXT, schema_version VARCHAR(20) NOT NULL DEFAULT 'v1',
    tenant_id UUID, brand_id UUID, processed_at TIMESTAMPTZ, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE dunning.outbox IS 'owner:dunning-collections-disputes | class:B | data_residency:required';
CREATE INDEX IF NOT EXISTS idx_dunning_outbox_pending ON dunning.outbox (created_at ASC) WHERE status = 'PENDING';
