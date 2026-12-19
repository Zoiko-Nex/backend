-- Carrier usage snapshots (MVNO-C business flows, section 6: ingest
-- account-specific usage). Each row is one read of a line's allowance
-- buckets from the carrier, through integration-ecosystem's canonical
-- provisioning.subscriber.usage. Raw usage is immutable: rows are appended,
-- never updated or deleted. Amounts stay exact decimal strings in the
-- carrier's unit.
--
-- Not rated or billed from here: reconciling to subscriptions and retail
-- rating is a separate, decided step.

CREATE TABLE IF NOT EXISTS usage.carrier_usage_snapshots (
    snapshot_id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID,
    msisdn                 VARCHAR(15)  NOT NULL,
    iccid_last4            VARCHAR(4)   NOT NULL,
    provider               VARCHAR(100) NOT NULL,
    contract_version       VARCHAR(50),
    provider_invocation_id UUID,
    read_at                TIMESTAMP WITH TIME ZONE NOT NULL,
    buckets                JSONB        NOT NULL,
    country_code           CHAR(2)      NOT NULL DEFAULT 'US',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'RECORDED',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by             VARCHAR(255),
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(255),
    deleted_at             TIMESTAMP WITH TIME ZONE,
    deleted_by             VARCHAR(255),
    correlation_id         VARCHAR(255),
    causation_id           VARCHAR(255),
    source_system          VARCHAR(100),
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    CONSTRAINT chk_carrier_usage_status CHECK (status IN ('RECORDED')),
    CONSTRAINT chk_carrier_usage_msisdn CHECK (msisdn ~ '^[0-9]{10,15}$')
);

CREATE INDEX IF NOT EXISTS idx_carrier_usage_line
    ON usage.carrier_usage_snapshots (tenant_id, msisdn, read_at DESC);

COMMENT ON TABLE usage.carrier_usage_snapshots IS
    'owner:usage-ingestion-mediation | class:A | data_residency:required';
