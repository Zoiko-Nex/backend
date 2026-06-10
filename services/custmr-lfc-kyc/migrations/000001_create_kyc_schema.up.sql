CREATE SCHEMA IF NOT EXISTS kyc;

-- KYC cases: one case per customer verification attempt
CREATE TABLE kyc.cases (
    case_id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id        UUID        NOT NULL,
    tenant_id          UUID        NOT NULL,
    brand_id           UUID        NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    status             TEXT        NOT NULL DEFAULT 'DRAFT'
                           CHECK (status IN ('DRAFT','SUBMITTED','IN_REVIEW','APPROVED','REJECTED','EXPIRED')),
    verification_level TEXT        NOT NULL DEFAULT 'BASIC'
                           CHECK (verification_level IN ('BASIC','ENHANCED','PEP_SANCTIONS')),
    risk_score         INTEGER     NOT NULL DEFAULT 50 CHECK (risk_score BETWEEN 0 AND 100),
    risk_level         TEXT        NOT NULL DEFAULT 'MEDIUM'
                           CHECK (risk_level IN ('LOW','MEDIUM','HIGH','BLOCKED')),
    provider_case_ref  TEXT,
    provider_name      TEXT,
    rejection_reason   TEXT,
    compliance_notes   TEXT,
    reviewed_by        TEXT,
    reviewed_at        TIMESTAMPTZ,
    expires_at         TIMESTAMPTZ,
    correlation_id     TEXT,
    trace_id           TEXT,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_kyc_cases_customer   ON kyc.cases (customer_id, tenant_id);
CREATE INDEX idx_kyc_cases_tenant     ON kyc.cases (tenant_id, created_at DESC);
CREATE INDEX idx_kyc_cases_status     ON kyc.cases (tenant_id, status);

-- KYC documents: identity documents uploaded per case
CREATE TABLE kyc.documents (
    document_id      UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    case_id          UUID        NOT NULL REFERENCES kyc.cases (case_id),
    customer_id      UUID        NOT NULL,
    tenant_id        UUID        NOT NULL,
    document_type    TEXT        NOT NULL
                         CHECK (document_type IN (
                             'PASSPORT','NATIONAL_ID','DRIVING_LICENCE',
                             'UTILITY_BILL','BANK_STATEMENT','COMPANY_REGISTRATION',
                             'PROOF_OF_ADDRESS','SELFIE'
                         )),
    document_number  TEXT,
    issuing_country  TEXT,
    issued_at        DATE,
    expires_at       DATE,
    storage_ref      TEXT        NOT NULL,
    mime_type        TEXT,
    file_size_bytes  BIGINT      NOT NULL DEFAULT 0,
    status           TEXT        NOT NULL DEFAULT 'UPLOADED'
                         CHECK (status IN ('PENDING','UPLOADED','VERIFIED','REJECTED','EXPIRED')),
    rejection_reason TEXT,
    verified_at      TIMESTAMPTZ,
    correlation_id   TEXT,
    trace_id         TEXT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_kyc_documents_case     ON kyc.documents (case_id, tenant_id);
CREATE INDEX idx_kyc_documents_customer ON kyc.documents (customer_id, tenant_id);

-- Lifecycle events: immutable audit trail of all customer lifecycle transitions
CREATE TABLE kyc.lifecycle_events (
    event_id       UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id    UUID        NOT NULL,
    tenant_id      UUID        NOT NULL,
    brand_id       UUID        NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    event_type     TEXT        NOT NULL,
    from_status    TEXT,
    to_status      TEXT,
    actor          TEXT,
    reason         TEXT,
    metadata       JSONB,
    correlation_id TEXT,
    trace_id       TEXT,
    occurred_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_kyc_lc_customer ON kyc.lifecycle_events (customer_id, tenant_id, occurred_at DESC);
CREATE INDEX idx_kyc_lc_tenant   ON kyc.lifecycle_events (tenant_id, occurred_at DESC);

-- Outbox: ADR-004 transactional outbox for event publishing
CREATE TABLE kyc.outbox (
    id             UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type TEXT        NOT NULL,
    aggregate_id   UUID        NOT NULL,
    event_type     TEXT        NOT NULL,
    payload_json   JSONB       NOT NULL,
    status         TEXT        NOT NULL DEFAULT 'PENDING'
                       CHECK (status IN ('PENDING','PROCESSED','FAILED')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_kyc_outbox_pending ON kyc.outbox (created_at ASC) WHERE status = 'PENDING';
