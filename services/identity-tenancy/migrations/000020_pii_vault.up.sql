-- Personal data vault (ZN-ADR-013, backend #219).
--
-- subjects: one row per person or company whose details are held, with the
-- subject's data key (DEK). The DEK is stored only wrapped by a key of the
-- subject's own in the key service (Vault transit). Erasure clears it here and
-- destroys that key there, so a database backup cannot be read either.
--
-- records: one row per pii_token. fields holds base64(nonce || AES-256-GCM
-- ciphertext) by field name, never plaintext. A change is a new record: a token
-- always means the same details.
--
-- Data class B. No row is deleted: an erased subject keeps its tokens, which
-- answer SHREDDED.
CREATE SCHEMA IF NOT EXISTS pii_vault;

CREATE TABLE IF NOT EXISTS pii_vault.subjects (
    id                     UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    subject_id             UUID         NOT NULL,
    wrapped_dek            TEXT,
    shredded_at            TIMESTAMP WITH TIME ZONE,
    shredded_by            VARCHAR(255),
    shred_reason           VARCHAR(50),
    country_code           VARCHAR(10)  NOT NULL DEFAULT 'US',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by             VARCHAR(255),
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(255),
    deleted_at             TIMESTAMP WITH TIME ZONE,
    deleted_by             VARCHAR(255),
    correlation_id         VARCHAR(255),
    causation_id           VARCHAR(255),
    source_system          VARCHAR(100) NOT NULL DEFAULT 'identity-tenancy',
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    CONSTRAINT uq_pii_subject UNIQUE (tenant_id, subject_id),
    CONSTRAINT chk_pii_subject_status CHECK (status IN ('ACTIVE','SHREDDED')),
    CONSTRAINT chk_pii_subject_shredded CHECK (
        (status = 'SHREDDED') = (shredded_at IS NOT NULL) AND (status = 'ACTIVE' OR wrapped_dek IS NULL))
);

CREATE TABLE IF NOT EXISTS pii_vault.records (
    pii_token              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    subject_ref            UUID         NOT NULL REFERENCES pii_vault.subjects(id) ON DELETE RESTRICT,
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    fields                 JSONB        NOT NULL,
    country_code           VARCHAR(10)  NOT NULL DEFAULT 'US',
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
    source_system          VARCHAR(100) NOT NULL DEFAULT 'identity-tenancy',
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    CONSTRAINT chk_pii_record_status CHECK (status IN ('STORED'))
);

CREATE INDEX IF NOT EXISTS idx_pii_records_subject ON pii_vault.records (subject_ref);

-- Tenant isolation as in 000008: defence in depth, the service connects as owner.
ALTER TABLE pii_vault.subjects ENABLE ROW LEVEL SECURITY;
ALTER TABLE pii_vault.records ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON pii_vault.subjects
    USING (tenant_id = current_setting('app.current_tenant_id', true)::uuid);
CREATE POLICY tenant_isolation ON pii_vault.records
    USING (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

COMMENT ON TABLE pii_vault.subjects IS 'owner:identity-tenancy | class:B | data_residency:required | pii:ENCRYPTED (ZN-ADR-013)';
COMMENT ON TABLE pii_vault.records IS 'owner:identity-tenancy | class:B | data_residency:required | pii:ENCRYPTED (ZN-ADR-013)';
