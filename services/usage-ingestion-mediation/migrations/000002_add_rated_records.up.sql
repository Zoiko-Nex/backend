-- Migration 000002: Rated Records
-- Stores the output of the rating engine for each normalised usage record.
-- All monetary values in minor units (ADR-011 — never float).

CREATE TABLE IF NOT EXISTS usage.rated_records (
    rated_id                   UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    normalised_id              UUID         NOT NULL REFERENCES usage.normalised_records(normalised_id),
    raw_record_id              UUID         NOT NULL,
    tenant_id                  UUID         NOT NULL,
    brand_id                   UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    jurisdiction_code          VARCHAR(50),

    -- Billability
    is_billable                BOOLEAN      NOT NULL DEFAULT true,
    non_billable_reason        VARCHAR(255),

    -- Product context
    product_id                 UUID,
    catalog_version_id         VARCHAR(100),
    charge_code                VARCHAR(100),

    -- Allowance (bundle consumption)
    allowance_id               UUID,
    allowance_consumed         NUMERIC(18,4) NOT NULL DEFAULT 0,
    allowance_unit             VARCHAR(20),

    -- Rate & charge (ADR-011: minor units)
    rate_per_unit              BIGINT        NOT NULL DEFAULT 0,
    quantity_rated             NUMERIC(18,4) NOT NULL DEFAULT 0,
    charge_amount_minor_units  BIGINT        NOT NULL DEFAULT 0,
    currency_code              VARCHAR(3)    NOT NULL,

    -- Tax
    tax_category               VARCHAR(100),
    tax_rate_bps               INT           NOT NULL DEFAULT 0,
    tax_amount_minor_units     BIGINT        NOT NULL DEFAULT 0,

    -- Usage classification
    usage_type                 VARCHAR(50)   NOT NULL,

    -- Partner cost (MVNO wholesale cost from MNO/MVNA)
    partner_cost_minor_units   BIGINT        NOT NULL DEFAULT 0,
    partner_currency_code      VARCHAR(3),
    partner_id                 UUID,

    -- Evidence & audit
    evidence_id                VARCHAR(255),
    rated_by                   VARCHAR(255)  NOT NULL DEFAULT 'SYSTEM',
    rated_at                   TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    correlation_id             VARCHAR(255),

    version                    INT           NOT NULL DEFAULT 1,
    created_at                 TIMESTAMPTZ   NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE usage.rated_records IS
    'owner:usage-ingestion-mediation | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_rated_tenant      ON usage.rated_records (tenant_id, rated_at DESC);
CREATE INDEX IF NOT EXISTS idx_rated_normalised  ON usage.rated_records (normalised_id);
CREATE INDEX IF NOT EXISTS idx_rated_subscriber  ON usage.rated_records (tenant_id, usage_type, rated_at DESC);
CREATE INDEX IF NOT EXISTS idx_rated_billable    ON usage.rated_records (tenant_id, is_billable, rated_at DESC);
