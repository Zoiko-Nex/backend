-- Tax & Jurisdiction Engine — Primary Schema
-- Service: tax-jurisdiction | Domain 8
-- ADR References: ZN-ADR-007, ZN-ADR-009, ZN-ADR-010, ZN-ADR-011
--
-- Tax decisions are Class A — append-only, correction by new decision only.
-- Billing asks this service; tax rules are NEVER hardcoded in billing.

CREATE SCHEMA IF NOT EXISTS tax;

-- ─── Jurisdiction Policies — Class B ──────────────────────────────────────────

CREATE TABLE IF NOT EXISTS tax.jurisdiction_policies (
    policy_id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50)  NOT NULL,
    country_code          CHAR(2)      NOT NULL,
    provider_name         VARCHAR(100) NOT NULL,  -- 'SURETAX','CERETAX','LOCAL_TABLE','MANUAL'
    policy_version        VARCHAR(100) NOT NULL,
    tax_category_map      JSONB,                  -- usage_type → tax_category mappings
    currency_code         CHAR(3)      NOT NULL,
    invoice_language_code VARCHAR(10)  NOT NULL DEFAULT 'en',
    invoice_locale_code   VARCHAR(20)  NOT NULL DEFAULT 'en-US',
    rounding_policy_id    VARCHAR(100) NOT NULL DEFAULT 'HALF_UP',
    reporting_duty        JSONB,                  -- reporting obligations for this jurisdiction
    pii_msisdn_classified BOOLEAN      NOT NULL DEFAULT FALSE,  -- ZN-ADR-013: is MSISDN PII here?
    status                VARCHAR(50)  NOT NULL DEFAULT 'ACTIVE'
                              CHECK (status IN ('DRAFT','ACTIVE','SUPERSEDED')),
    effective_from        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    effective_to          TIMESTAMPTZ,
    correlation_id        VARCHAR(255),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE tax.jurisdiction_policies IS
    'owner:tax-jurisdiction | class:B | data_residency:required';

CREATE UNIQUE INDEX IF NOT EXISTS idx_jurisdiction_active ON tax.jurisdiction_policies
    (tenant_id, jurisdiction_code, status, effective_from)
    WHERE status = 'ACTIVE';

-- ─── Tax Decisions — Class A ──────────────────────────────────────────────────
-- Every tax determination is recorded as an immutable decision.
-- Billing stores the returned tax_decision_id; the decision proves what was computed and why.

CREATE TABLE IF NOT EXISTS tax.decisions (
    tax_decision_id       UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    jurisdiction_code     VARCHAR(50)  NOT NULL,
    country_code          CHAR(2)      NOT NULL,

    -- What was taxed
    aggregate_type        VARCHAR(100) NOT NULL,  -- 'Invoice','RatedCharge','Adjustment'
    aggregate_id          UUID         NOT NULL,
    tax_category          VARCHAR(100) NOT NULL,
    usage_type            VARCHAR(50),

    -- Provider response
    provider_name         VARCHAR(100) NOT NULL,
    policy_version_id     VARCHAR(100) NOT NULL,
    provider_request_id   VARCHAR(255),
    provider_raw_response JSONB,

    -- ADR-011: exact money — all amounts in minor units
    taxable_amount_minor_units BIGINT  NOT NULL,
    tax_amount_minor_units     BIGINT  NOT NULL,
    currency_code         CHAR(3)      NOT NULL,
    rounding_policy_id    VARCHAR(100) NOT NULL DEFAULT 'HALF_UP',

    -- Breakdown by tax type (e.g. federal, state, surcharge)
    tax_breakdown         JSONB,

    -- Fallback handling
    is_fallback           BOOLEAN      NOT NULL DEFAULT FALSE,  -- TRUE if provider timed out and cached table used
    fallback_reason       TEXT,

    -- Class A
    immutable_after_status VARCHAR(50) DEFAULT 'RECORDED',
    evidence_id           VARCHAR(255),

    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    trace_id              VARCHAR(255),
    decided_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    version               INT          NOT NULL DEFAULT 1
);

COMMENT ON TABLE tax.decisions IS
    'owner:tax-jurisdiction | class:A | data_residency:required';

COMMENT ON COLUMN tax.decisions.is_fallback IS
    'TRUE when the live tax provider was unavailable and a cached/static table was used. Must trigger reconciliation review.';

CREATE INDEX IF NOT EXISTS idx_tax_decisions_aggregate ON tax.decisions (aggregate_type, aggregate_id);
CREATE INDEX IF NOT EXISTS idx_tax_decisions_tenant    ON tax.decisions (tenant_id, decided_at DESC);
CREATE INDEX IF NOT EXISTS idx_tax_decisions_juris     ON tax.decisions (tenant_id, jurisdiction_code, decided_at DESC);

-- ─── Outbox ───────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS tax.outbox (
    id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type  VARCHAR(100) NOT NULL,
    aggregate_id    UUID         NOT NULL,
    event_type      VARCHAR(255) NOT NULL,
    payload_json    JSONB        NOT NULL,
    status          VARCHAR(50)  NOT NULL DEFAULT 'PENDING'
                        CHECK (status IN ('PENDING','PROCESSED','FAILED')),
    retry_count     INT          NOT NULL DEFAULT 0,
    last_error      TEXT,
    schema_version  VARCHAR(20)  NOT NULL DEFAULT 'v1',
    tenant_id       UUID,
    brand_id        UUID,
    processed_at    TIMESTAMPTZ,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE tax.outbox IS
    'owner:tax-jurisdiction | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_tax_outbox_pending ON tax.outbox (created_at ASC) WHERE status = 'PENDING';
