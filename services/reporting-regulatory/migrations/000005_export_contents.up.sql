-- Export contents (backend #196). A generated export keeps its content here,
-- with the SHA-256 of the exact bytes, so the report given to a regulator can
-- be shown unchanged later. The FCC SIM-change record (47 CFR 64.2010(h)(8))
-- must be kept at least three years: rows are never updated or deleted.
--
-- Data class C (derived and rebuildable from its sources, whose ids it keeps),
-- but held unchanged as the record of what was reported.

CREATE TABLE IF NOT EXISTS reporting.export_contents (
    export_id              UUID         PRIMARY KEY REFERENCES reporting.regulatory_exports(export_id) ON DELETE RESTRICT,
    tenant_id              UUID         NOT NULL,
    brand_id               UUID,
    content_type           VARCHAR(100) NOT NULL,
    content                TEXT         NOT NULL,
    content_sha256         CHAR(64)     NOT NULL,
    country_code           CHAR(2)      NOT NULL DEFAULT 'US',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'STORED',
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
    CONSTRAINT chk_export_content_status CHECK (status IN ('STORED'))
);

CREATE INDEX IF NOT EXISTS idx_export_contents_tenant ON reporting.export_contents (tenant_id, created_at);

COMMENT ON TABLE reporting.export_contents IS
    'owner:reporting-regulatory | class:C | data_residency:required';
