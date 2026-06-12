-- Integration Ecosystem — Primary Schema
-- Service: integration-ecosystem | Domain 17

CREATE SCHEMA IF NOT EXISTS integration;

CREATE TABLE IF NOT EXISTS integration.connectors (
    connector_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    connector_name        VARCHAR(255) NOT NULL,
    connector_type        VARCHAR(100) NOT NULL
                              CHECK (connector_type IN ('TAX_PROVIDER','PAYMENT_GATEWAY','MOBILE_MONEY','ILD_CARRIER','ESIM_RSP','KYC_VENDOR','ROAMING_CLEARING','DEVICE_PROTECTION','CRM','ERP','ANALYTICS')),
    provider_name         VARCHAR(100) NOT NULL,
    status                VARCHAR(50)  NOT NULL DEFAULT 'ACTIVE'
                              CHECK (status IN ('DRAFT','ACTIVE','SUSPENDED','RETIRED')),
    base_url              VARCHAR(500),
    api_version           VARCHAR(50),
    auth_type             VARCHAR(50)  NOT NULL CHECK (auth_type IN ('OAUTH2_CLIENT_CREDENTIALS','API_KEY','MTLS','HMAC')),
    -- Credentials stored in Vault — never plaintext here
    vault_credential_path VARCHAR(500) NOT NULL,
    sandbox_vault_path    VARCHAR(500),
    rate_limit_per_minute INT,
    timeout_ms            INT          NOT NULL DEFAULT 5000,
    retry_policy          JSONB,
    health_check_url      VARCHAR(500),
    webhook_secret_vault_path VARCHAR(500),
    contract_version      VARCHAR(100),
    evidence_id           VARCHAR(255),
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version               INT          NOT NULL DEFAULT 1
);

COMMENT ON TABLE integration.connectors IS
    'owner:integration-ecosystem | class:B | data_residency:required';

COMMENT ON COLUMN integration.connectors.vault_credential_path IS
    'AI Build Contract: credentials stored in HashiCorp Vault. NEVER in this table.';

CREATE INDEX IF NOT EXISTS idx_connectors_tenant ON integration.connectors (tenant_id, connector_type, status);

CREATE TABLE IF NOT EXISTS integration.dlq_records (
    dlq_id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    connector_id          UUID         NOT NULL,
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    event_type            VARCHAR(255) NOT NULL,
    payload_json          JSONB        NOT NULL,
    failure_reason        TEXT         NOT NULL,
    retry_count           INT          NOT NULL DEFAULT 0,
    status                VARCHAR(50)  NOT NULL DEFAULT 'PENDING'
                              CHECK (status IN ('PENDING','REPROCESSED','WRITTEN_OFF')),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE integration.dlq_records IS
    'owner:integration-ecosystem | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_dlq_connector ON integration.dlq_records (connector_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_dlq_tenant    ON integration.dlq_records (tenant_id, status, created_at DESC);
