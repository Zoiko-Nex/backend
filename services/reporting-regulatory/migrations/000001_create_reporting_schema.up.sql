-- Reporting & Regulatory — Primary Schema
-- Service: reporting-regulatory | Domain 18
-- Class C: derived/rebuildable. MUST NOT become source of truth.

CREATE SCHEMA IF NOT EXISTS reporting;

CREATE TABLE IF NOT EXISTS reporting.regulatory_exports (
    export_id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50)  NOT NULL,
    export_type           VARCHAR(100) NOT NULL,  -- e.g. 'TELECOM_REG_REPORT','TAX_FILING','KYC_REGISTER'
    report_period         VARCHAR(20)  NOT NULL,
    status                VARCHAR(50)  NOT NULL DEFAULT 'GENERATING'
                              CHECK (status IN ('GENERATING','READY','SUBMITTED','ACKNOWLEDGED','FAILED')),
    -- Storage reference to the generated export file
    storage_ref           VARCHAR(500),
    -- Cryptographic proof: export must be signed and linked to evidence
    signing_key_id        VARCHAR(500),
    signature             TEXT,
    evidence_id           VARCHAR(255),
    policy_version_id     VARCHAR(100),
    source_ids            JSONB,    -- list of source event/aggregate IDs used to build this export
    submitted_at          TIMESTAMPTZ,
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version               INT          NOT NULL DEFAULT 1
);

COMMENT ON TABLE reporting.regulatory_exports IS
    'owner:reporting-regulatory | class:C | data_residency:required';

COMMENT ON COLUMN reporting.regulatory_exports.source_ids IS
    'Class C rule: must carry source_ids to trace back to Class A/B truth. Can be regenerated from evidence.';

COMMENT ON COLUMN reporting.regulatory_exports.evidence_id IS
    'Regulatory exports must be signed and evidenced for regulatory defensibility (ZN-ADR-012).';

CREATE INDEX IF NOT EXISTS idx_regulatory_tenant ON reporting.regulatory_exports (tenant_id, export_type, report_period);
CREATE INDEX IF NOT EXISTS idx_regulatory_status ON reporting.regulatory_exports (tenant_id, status);
