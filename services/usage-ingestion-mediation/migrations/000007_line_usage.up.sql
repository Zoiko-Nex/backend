-- What each line used, by day, from ordering's daily readings at the carrier
-- (issue #114). Counted for reports and checks only; never charged from.

-- The last count of each allowance, to tell what is new in the next one.
CREATE TABLE IF NOT EXISTS usage.line_buckets (
    tenant_id              UUID          NOT NULL,
    line_reference         UUID          NOT NULL,
    bucket                 TEXT          NOT NULL,
    brand_id               UUID          NOT NULL,
    used                   NUMERIC(20,6) NOT NULL,
    read_at                TIMESTAMPTZ   NOT NULL,

    country_code           VARCHAR(3)    NOT NULL DEFAULT '',
    jurisdiction_code      VARCHAR(50)   NOT NULL DEFAULT '',
    data_residency_region  VARCHAR(50)   NOT NULL DEFAULT 'us-east-1',
    version                INT           NOT NULL DEFAULT 1,
    created_at             TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    created_by             VARCHAR(255)  NOT NULL DEFAULT 'service:usage-ingestion-mediation',
    updated_at             TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    updated_by             VARCHAR(255)  NOT NULL DEFAULT 'service:usage-ingestion-mediation',
    deleted_at             TIMESTAMPTZ,
    deleted_by             VARCHAR(255),
    correlation_id         TEXT          NOT NULL DEFAULT '',
    causation_id           TEXT          NOT NULL DEFAULT '',
    trace_id               TEXT          NOT NULL DEFAULT '',
    source_system          VARCHAR(100)  NOT NULL DEFAULT 'order-management-provisioning',
    evidence_id            TEXT          NOT NULL DEFAULT '',
    PRIMARY KEY (tenant_id, line_reference, bucket)
);
COMMENT ON TABLE usage.line_buckets IS
    'owner:usage-ingestion-mediation | class:C | last carrier count of each allowance of a line | data_residency:required';

CREATE TABLE IF NOT EXISTS usage.line_usage_days (
    tenant_id              UUID          NOT NULL,
    line_reference         UUID          NOT NULL,
    day                    DATE          NOT NULL,
    category               VARCHAR(10)   NOT NULL CHECK (category IN ('DATA', 'VOICE', 'SMS')),
    internal               BOOLEAN       NOT NULL,
    brand_id               UUID          NOT NULL,
    -- MB (1024 KB), minutes or messages.
    amount                 NUMERIC(20,6) NOT NULL CHECK (amount >= 0),

    country_code           VARCHAR(3)    NOT NULL DEFAULT '',
    jurisdiction_code      VARCHAR(50)   NOT NULL DEFAULT '',
    data_residency_region  VARCHAR(50)   NOT NULL DEFAULT 'us-east-1',
    version                INT           NOT NULL DEFAULT 1,
    created_at             TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    created_by             VARCHAR(255)  NOT NULL DEFAULT 'service:usage-ingestion-mediation',
    updated_at             TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    updated_by             VARCHAR(255)  NOT NULL DEFAULT 'service:usage-ingestion-mediation',
    deleted_at             TIMESTAMPTZ,
    deleted_by             VARCHAR(255),
    correlation_id         TEXT          NOT NULL DEFAULT '',
    causation_id           TEXT          NOT NULL DEFAULT '',
    trace_id               TEXT          NOT NULL DEFAULT '',
    source_system          VARCHAR(100)  NOT NULL DEFAULT 'order-management-provisioning',
    evidence_id            TEXT          NOT NULL DEFAULT '',
    PRIMARY KEY (tenant_id, line_reference, day, category, internal)
);
CREATE INDEX IF NOT EXISTS idx_line_usage_brand ON usage.line_usage_days (tenant_id, brand_id, day);
COMMENT ON TABLE usage.line_usage_days IS
    'owner:usage-ingestion-mediation | class:C | what each line used a day, from carrier counts | data_residency:required';
