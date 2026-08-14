-- Integration Ecosystem — ZN-INT-EXT-001 v2.1 Complete Entities
-- Service: integration-ecosystem | Domain 18

CREATE TABLE IF NOT EXISTS integration.network_routes (
    route_id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    destination_name      VARCHAR(120) NOT NULL,
    target_host           VARCHAR(255) NOT NULL,
    target_port           INT          NOT NULL DEFAULT 443,
    allowed_scheme        VARCHAR(10)  NOT NULL DEFAULT 'https' CHECK (allowed_scheme IN ('http','https')),
    is_private_network    BOOLEAN      NOT NULL DEFAULT FALSE,
    is_approved           BOOLEAN      NOT NULL DEFAULT TRUE,
    approved_by           VARCHAR(255) NOT NULL,
    approved_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS integration.quarantine_records (
    quarantine_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    connection_id         UUID,
    source_type           VARCHAR(30)  NOT NULL CHECK (source_type IN ('API','WEBHOOK','STREAM','MFT','B2B')),
    reason_code           VARCHAR(50)  NOT NULL CHECK (reason_code IN ('SECURITY_FAILURE','TENANT_AMBIGUITY','INTEGRITY_FAILURE','MALICIOUS_PAYLOAD','SCHEMA_INVALID','RECONCILIATION_CONFLICT')),
    description           VARCHAR(500) NOT NULL,
    raw_payload_ref       VARCHAR(255),
    headers_json          JSONB,
    correlation_id        VARCHAR(255),
    status                VARCHAR(20)  NOT NULL DEFAULT 'QUARANTINED' CHECK (status IN ('QUARANTINED','UNDER_REVIEW','REPROCESSED','DISCARDED')),
    reviewed_by           VARCHAR(255),
    reviewed_at           TIMESTAMPTZ,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_quarantine_records_tenant ON integration.quarantine_records (tenant_id, status);

CREATE TABLE IF NOT EXISTS integration.file_profiles (
    profile_id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    partner_id            UUID,
    dataset_name          VARCHAR(120) NOT NULL,
    scope_type            VARCHAR(20)  NOT NULL DEFAULT 'TENANT' CHECK (scope_type IN ('PLATFORM','PARTNER','TENANT')),
    file_pattern          VARCHAR(255) NOT NULL,
    format                VARCHAR(20)  NOT NULL CHECK (format IN ('CSV','XML','FIXED_WIDTH','JSON')),
    is_encrypted          BOOLEAN      NOT NULL DEFAULT FALSE,
    encryption_algorithm  VARCHAR(50)  DEFAULT 'OpenPGP',
    tenant_resolver_field VARCHAR(120),
    max_size_bytes        BIGINT       NOT NULL DEFAULT 104857600,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS integration.file_transfers (
    transfer_id           UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    profile_id            UUID         NOT NULL REFERENCES integration.file_profiles(profile_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    file_name             VARCHAR(255) NOT NULL,
    file_size_bytes       BIGINT       NOT NULL,
    sha256_checksum       VARCHAR(64)  NOT NULL,
    status                VARCHAR(30)  NOT NULL DEFAULT 'DETECTED' 
                          CHECK (status IN ('DETECTED','RECEIVED','INTEGRITY_VERIFIED','DECRYPTED_SCANNED','SCHEMA_VALIDATED','PROCESSING','PROCESSED','ACKNOWLEDGED','REJECTED','QUARANTINED')),
    record_count          INT          NOT NULL DEFAULT 0,
    processed_count       INT          NOT NULL DEFAULT 0,
    error_count           INT          NOT NULL DEFAULT 0,
    started_at            TIMESTAMPTZ,
    completed_at          TIMESTAMPTZ,
    error_summary         VARCHAR(500),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_file_transfers_tenant ON integration.file_transfers (tenant_id, status);

CREATE TABLE IF NOT EXISTS integration.external_identifiers (
    mapping_id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    partner_id            UUID         NOT NULL,
    external_resource_type VARCHAR(80) NOT NULL,
    external_id           VARCHAR(255) NOT NULL,
    canonical_resource_type VARCHAR(80) NOT NULL,
    canonical_id          VARCHAR(255) NOT NULL,
    effective_from        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    effective_to          TIMESTAMPTZ,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_external_identifier UNIQUE (tenant_id, partner_id, external_resource_type, external_id)
);

CREATE INDEX IF NOT EXISTS idx_external_ids_canonical ON integration.external_identifiers (canonical_resource_type, canonical_id);

CREATE TABLE IF NOT EXISTS integration.reconciliation_profiles (
    profile_id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    domain_name           VARCHAR(80)  NOT NULL,
    partner_name          VARCHAR(120) NOT NULL,
    reconciliation_type   VARCHAR(40)  NOT NULL DEFAULT 'THREE_WAY' CHECK (reconciliation_type IN ('TWO_WAY','THREE_WAY')),
    tolerance_amount      NUMERIC(18,4) NOT NULL DEFAULT 0.0000,
    currency              VARCHAR(3)   NOT NULL DEFAULT 'USD',
    is_active             BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS integration.reconciliation_runs (
    run_id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    profile_id            UUID         NOT NULL REFERENCES integration.reconciliation_profiles(profile_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    period_start          TIMESTAMPTZ  NOT NULL,
    period_end            TIMESTAMPTZ  NOT NULL,
    status                VARCHAR(30)  NOT NULL DEFAULT 'RUNNING' CHECK (status IN ('RUNNING','MATCHED','DISCREPANCY_FOUND','FAILED')),
    total_records         INT          NOT NULL DEFAULT 0,
    matched_records       INT          NOT NULL DEFAULT 0,
    discrepancy_records   INT          NOT NULL DEFAULT 0,
    total_variance        NUMERIC(18,4) NOT NULL DEFAULT 0.0000,
    currency              VARCHAR(3)   NOT NULL DEFAULT 'USD',
    executed_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    completed_at          TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS integration.incidents (
    incident_id           UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    connection_id         UUID,
    partner_name          VARCHAR(120) NOT NULL,
    severity              VARCHAR(20)  NOT NULL DEFAULT 'P2' CHECK (severity IN ('P1','P2','P3','P4')),
    title                 VARCHAR(255) NOT NULL,
    description           TEXT         NOT NULL,
    status                VARCHAR(20)  NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','INVESTIGATING','RESOLVED','CLOSED')),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    resolved_at           TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_incidents_tenant ON integration.incidents (tenant_id, status);
