-- Tax & Jurisdiction Engine — Exemptions
-- Service: tax-jurisdiction | Domain 10
-- ADR References: ZN-ADR-009, ZN-ADR-010, ZN-ADR-011
--
-- Exemption certificates allow a customer/entity to be zero-rated for a given
-- jurisdiction (and optionally a specific tax category). The Tax Engine
-- validates an exemption at determination time and records the exemption_id
-- on the resulting (immutable) tax decision.

-- ─── Tax Exemptions — Class B ─────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS tax.exemptions (
    exemption_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    customer_id           UUID         NOT NULL,
    jurisdiction_code     VARCHAR(50)  NOT NULL,
    tax_category          VARCHAR(100),               -- NULL = applies to all categories

    certificate_ref       VARCHAR(255) NOT NULL,      -- external certificate reference
    exemption_reason      VARCHAR(255) NOT NULL DEFAULT '',
    status                VARCHAR(50)  NOT NULL DEFAULT 'ACTIVE'
                              CHECK (status IN ('ACTIVE','REVOKED','EXPIRED')),

    valid_from            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    valid_to              TIMESTAMPTZ,                -- NULL = no expiry

    evidence_id           VARCHAR(255),
    correlation_id        VARCHAR(255),

    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255)
);

COMMENT ON TABLE tax.exemptions IS
    'owner:tax-jurisdiction | class:B | data_residency:required | state_machine:ACTIVE→REVOKED/EXPIRED';

CREATE INDEX IF NOT EXISTS idx_tax_exemptions_lookup ON tax.exemptions
    (tenant_id, customer_id, jurisdiction_code, status);

-- ─── Link exemptions to tax decisions ─────────────────────────────────────────
ALTER TABLE tax.decisions
    ADD COLUMN IF NOT EXISTS exemption_id UUID;

COMMENT ON COLUMN tax.decisions.exemption_id IS
    'When set, the decision was zero-rated due to a validated exemption certificate.';
