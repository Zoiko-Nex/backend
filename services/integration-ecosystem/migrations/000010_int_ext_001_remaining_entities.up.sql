-- Migration 000010: ZN-INT-EXT-001 v2.1 Remaining §36 Entities
-- Adds: integration_connections, integration_interfaces, integration_schema_versions,
--       integration_mapping_versions, integration_sla_profiles, integration_rate_limit_profiles,
--       integration_health_snapshots, telecom_gateways, as2_partners, mtls_profiles
--
-- All changes are additive (EXPAND only). No existing tables modified.

-- ─────────────────────────────────────────────────────────────────────────────
-- §36 — integration_connections & integration_interfaces
-- A connector may serve many connection instances (e.g. prod vs DR endpoint)
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.integration_connections (
    connection_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connector_id          UUID         NOT NULL REFERENCES integration.connectors(connector_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    connection_name       VARCHAR(120) NOT NULL,
    environment           VARCHAR(20)  NOT NULL DEFAULT 'PRODUCTION' CHECK (environment IN ('SANDBOX','PRODUCTION')),
    connection_mode       VARCHAR(40)  NOT NULL DEFAULT 'DEDICATED_TENANT'
                              CHECK (connection_mode IN ('DEDICATED_TENANT','SHARED_PARTNER_MULTI_TENANT')),
    status                VARCHAR(30)  NOT NULL DEFAULT 'ACTIVE'
                              CHECK (status IN ('ACTIVE','READ_ONLY','INBOUND_DISABLED','OUTBOUND_DISABLED','QUARANTINE','DISABLED')),
    endpoint_url          VARCHAR(500),
    region                VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    -- Emergency kill switch — ABSOLUTE ≤15 min (NFR-INT-05)
    kill_switched_at      TIMESTAMPTZ,
    kill_switch_reason    VARCHAR(500),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE integration.integration_connections IS
    'owner:integration-ecosystem | class:B | §36 — each connection independently disableable (INT-ARC-003, NFR-INT-05)';
COMMENT ON COLUMN integration.integration_connections.status IS
    'INT-ARC-003: ACTIVE | READ_ONLY | INBOUND_DISABLED | OUTBOUND_DISABLED | QUARANTINE | DISABLED';

CREATE INDEX IF NOT EXISTS idx_connections_tenant    ON integration.integration_connections (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_connections_connector ON integration.integration_connections (connector_id, environment);

CREATE TABLE IF NOT EXISTS integration.integration_interfaces (
    interface_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id         UUID         NOT NULL REFERENCES integration.integration_connections(connection_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    interface_name        VARCHAR(120) NOT NULL,
    protocol              VARCHAR(30)  NOT NULL CHECK (protocol IN ('REST','WEBHOOK','SFTP','AS2','SOAP','SMPP','SIP','ESIM_RSP','STREAM')),
    direction             VARCHAR(20)  NOT NULL DEFAULT 'BIDIRECTIONAL' CHECK (direction IN ('INBOUND','OUTBOUND','BIDIRECTIONAL')),
    schema_version_id     UUID,
    idd_reference         VARCHAR(80),   -- e.g. ZN-INT-IDD-001
    is_certified          BOOLEAN      NOT NULL DEFAULT FALSE,
    certified_at          TIMESTAMPTZ,
    status                VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','DEPRECATED','RETIRED')),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_interfaces_connection ON integration.integration_interfaces (connection_id, status);

-- ─────────────────────────────────────────────────────────────────────────────
-- §36 — Schema & Mapping Version Registry (INT-API-006, INT-ARC-012)
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.integration_schema_versions (
    schema_version_id     UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    schema_name           VARCHAR(120) NOT NULL,
    schema_type           VARCHAR(30)  NOT NULL CHECK (schema_type IN ('OPENAPI','ASYNCAPI','JSON_SCHEMA','XSD','PROTOBUF','CUSTOM')),
    version               VARCHAR(40)  NOT NULL,
    content_url           VARCHAR(500),
    content_hash          VARCHAR(64),
    compatibility_mode    VARCHAR(30)  NOT NULL DEFAULT 'BACKWARD' CHECK (compatibility_mode IN ('FULL','BACKWARD','FORWARD','NONE')),
    is_active             BOOLEAN      NOT NULL DEFAULT TRUE,
    deprecated_at         TIMESTAMPTZ,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_schema_version UNIQUE (schema_name, version)
);

CREATE TABLE IF NOT EXISTS integration.integration_mapping_versions (
    mapping_id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    mapping_name          VARCHAR(120) NOT NULL,
    source_schema_id      UUID         REFERENCES integration.integration_schema_versions(schema_version_id),
    target_schema_id      UUID         REFERENCES integration.integration_schema_versions(schema_version_id),
    version               VARCHAR(40)  NOT NULL,
    -- INT-ARC-012: unregistered mappings embedded only in code are a certification failure
    mapping_spec_url      VARCHAR(500),
    mapping_spec_hash     VARCHAR(64),
    is_registered         BOOLEAN      NOT NULL DEFAULT FALSE,
    is_active             BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_mapping_version UNIQUE (mapping_name, version)
);

COMMENT ON COLUMN integration.integration_mapping_versions.is_registered IS
    'INT-ARC-012: MUST be TRUE before production. Unregistered mappings = certification failure.';

-- ─────────────────────────────────────────────────────────────────────────────
-- §36 — SLA Profiles & Rate Limit Profiles (INT-API-018, INT-OBS-007)
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.integration_sla_profiles (
    sla_profile_id        UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    profile_name          VARCHAR(120) NOT NULL,
    availability_target   NUMERIC(5,2) NOT NULL DEFAULT 99.95 CHECK (availability_target BETWEEN 0 AND 100),
    latency_p95_ms        INT          NOT NULL DEFAULT 1000,
    latency_p99_ms        INT          NOT NULL DEFAULT 3000,
    rto_minutes           INT          NOT NULL DEFAULT 60,
    rpo_minutes           INT          NOT NULL DEFAULT 15,
    backlog_threshold     INT          NOT NULL DEFAULT 1000,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS integration.integration_rate_limit_profiles (
    rate_profile_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    profile_name          VARCHAR(120) NOT NULL,
    requests_per_minute   INT          NOT NULL DEFAULT 1000,
    requests_per_second   INT          NOT NULL DEFAULT 50,
    burst_allowance       INT          NOT NULL DEFAULT 100,
    concurrency_limit     INT          NOT NULL DEFAULT 20,
    -- Per-partner bulkhead so one provider can't exhaust shared capacity (INT-API-019)
    per_connector_limit   INT          NOT NULL DEFAULT 10,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE integration.integration_rate_limit_profiles IS
    'INT-API-018/019: per-partner concurrency bulkheads. One provider cannot exhaust shared capacity.';

-- ─────────────────────────────────────────────────────────────────────────────
-- §36 — Partner Health Snapshots (§29, INT-OBS-004)
-- HEALTHY | DEGRADED | UNAVAILABLE | MAINTENANCE | DISABLED | SECURITY_HOLD | RECONCILIATION_HOLD
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.integration_health_snapshots (
    snapshot_id           UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id         UUID         NOT NULL REFERENCES integration.integration_connections(connection_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    health_state          VARCHAR(30)  NOT NULL CHECK (health_state IN ('HEALTHY','DEGRADED','UNAVAILABLE','MAINTENANCE','DISABLED','SECURITY_HOLD','RECONCILIATION_HOLD')),
    availability_pct      NUMERIC(5,2),
    latency_p95_ms        INT,
    error_rate_pct        NUMERIC(5,2),
    dlq_depth             INT          NOT NULL DEFAULT 0,
    last_success_at       TIMESTAMPTZ,
    last_failure_at       TIMESTAMPTZ,
    failure_reason        VARCHAR(500),
    sampled_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_health_snapshots_connection ON integration.integration_health_snapshots (connection_id, sampled_at DESC);

-- ─────────────────────────────────────────────────────────────────────────────
-- §22 — Telecom Gateway Registry (SMPP, SIP, eSIM RSP, Roaming)
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.telecom_gateways (
    gateway_id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    gateway_name          VARCHAR(120) NOT NULL,
    gateway_type          VARCHAR(30)  NOT NULL
                              CHECK (gateway_type IN ('SMPP','SIP_SBC','ESIM_RSP_CONSUMER','ESIM_RSP_IOT','ROAMING_TAP3','ROAMING_NRTRDE','NUMBER_PORTABILITY')),
    provider_name         VARCHAR(120) NOT NULL,
    host                  VARCHAR(255) NOT NULL,
    port                  INT          NOT NULL,
    -- SMPP-specific
    smpp_system_id        VARCHAR(80),
    smpp_throughput_tps   INT,
    smpp_window_size      INT          NOT NULL DEFAULT 10,
    -- eSIM RSP spec version (§22.4 INT-TEL-007: IDD pins exact contracted version)
    rsp_spec_version      VARCHAR(20),   -- e.g. SGP.22-v2.7, SGP.32-v1.3
    -- Roaming
    tap3_contract_version VARCHAR(20),
    nrtrde_enabled        BOOLEAN      NOT NULL DEFAULT FALSE,
    status                VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','SUSPENDED','DECOMMISSIONED')),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON COLUMN integration.telecom_gateways.rsp_spec_version IS
    'INT-TEL-007: IDD must pin the exact contracted SGP.22/SGP.32 version. Do NOT use "latest".';
COMMENT ON COLUMN integration.telecom_gateways.smpp_throughput_tps IS
    'INT-TEL-001: Provider throughput/window limits enforced here as data, not code constants.';

CREATE INDEX IF NOT EXISTS idx_telecom_gateways_tenant ON integration.telecom_gateways (tenant_id, gateway_type, status);

-- ─────────────────────────────────────────────────────────────────────────────
-- §20 — AS2 / B2B Partner Registry (INT-B2B-001)
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.as2_partners (
    as2_partner_id        UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    partner_name          VARCHAR(120) NOT NULL,
    as2_id_local          VARCHAR(128) NOT NULL,   -- Our AS2 ID
    as2_id_remote         VARCHAR(128) NOT NULL,   -- Partner AS2 ID
    partner_url           VARCHAR(500) NOT NULL,
    -- Signing & encryption (RFC 4130, INT-B2B-001)
    signing_required      BOOLEAN      NOT NULL DEFAULT TRUE,
    encryption_required   BOOLEAN      NOT NULL DEFAULT TRUE,
    mdn_mode              VARCHAR(20)  NOT NULL DEFAULT 'SYNC' CHECK (mdn_mode IN ('SYNC','ASYNC','NONE')),
    mdn_signing_required  BOOLEAN      NOT NULL DEFAULT TRUE,
    cert_serial           VARCHAR(120),
    cert_expires_at       TIMESTAMPTZ,
    -- Monitoring: INT-B2B-003 certificate expiry alerting ≥30 days
    cert_alert_days       INT          NOT NULL DEFAULT 30,
    status                VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','SUSPENDED','DECOMMISSIONED')),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE integration.as2_partners IS
    'INT-B2B-001: RFC 4130 AS2 signed/encrypted exchanges. Signed MDNs required for financial payloads.';
COMMENT ON COLUMN integration.as2_partners.cert_alert_days IS
    'INT-B2B-003 / INT-SEC-009: Certificate expiry alerting must begin ≥30 days before expiry.';

CREATE INDEX IF NOT EXISTS idx_as2_partners_tenant ON integration.as2_partners (tenant_id, status);

-- ─────────────────────────────────────────────────────────────────────────────
-- §23 — mTLS Security Profiles (ADR-013, INT-SEC-005)
-- High-risk financial/provisioning partner connections require mTLS
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS integration.mtls_profiles (
    mtls_profile_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id         UUID         NOT NULL REFERENCES integration.integration_connections(connection_id) ON DELETE CASCADE,
    tenant_id             UUID         NOT NULL,
    risk_tier             VARCHAR(20)  NOT NULL DEFAULT 'HIGH' CHECK (risk_tier IN ('HIGH','MEDIUM','LOW')),
    -- Cert stored in managed secrets — never plaintext (INT-SEC-007)
    client_cert_vault_path VARCHAR(500) NOT NULL,
    ca_bundle_vault_path  VARCHAR(500) NOT NULL,
    server_name_indicator VARCHAR(255),
    tls_min_version       VARCHAR(10)  NOT NULL DEFAULT 'TLS1.3' CHECK (tls_min_version IN ('TLS1.2','TLS1.3')),
    -- Zero-downtime rotation (INT-SEC-006): overlap window stored as data
    cert_serial           VARCHAR(120),
    cert_expires_at       TIMESTAMPTZ,
    prev_cert_serial      VARCHAR(120),
    prev_cert_expires_at  TIMESTAMPTZ,  -- Overlap window until this time
    rotation_due_at       TIMESTAMPTZ,
    last_verified_at      TIMESTAMPTZ,
    status                VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','ROTATION_PENDING','EXPIRED','REVOKED')),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE integration.mtls_profiles IS
    'ADR-013 / INT-SEC-005: mTLS mandatory for high-risk financial/provisioning partner interfaces.';
COMMENT ON COLUMN integration.mtls_profiles.prev_cert_expires_at IS
    'INT-SEC-006: Zero-downtime overlap rotation. Both certs valid until this timestamp.';
COMMENT ON COLUMN integration.mtls_profiles.tls_min_version IS
    'INT-SEC-004 / BCP 195: TLS 1.3 preferred; TLS 1.2 permitted for compat. TLS 1.0/1.1 PROHIBITED.';

CREATE INDEX IF NOT EXISTS idx_mtls_profiles_connection ON integration.mtls_profiles (connection_id, status);
CREATE INDEX IF NOT EXISTS idx_mtls_cert_expiry ON integration.mtls_profiles (cert_expires_at) WHERE status = 'ACTIVE';
