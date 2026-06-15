-- Fraud & Risk — Primary Schema
-- Service: fraud-risk | Domain 16
-- ADR References: ZN-ADR-007, ZN-ADR-009, ZN-ADR-010
--
-- Fraud & Risk is separate from Revenue Assurance (different engines).
-- AI scores are stored here. AI cannot directly write to Class A records.
-- Fraud cases produce recommendations only — governed workflow enacts action.

CREATE SCHEMA IF NOT EXISTS fraud;

-- ─── Fraud Cases — Class B ────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS fraud.cases (
    fraud_case_id         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    country_code          VARCHAR(10)  NOT NULL DEFAULT '',
    jurisdiction_code     VARCHAR(50)  NOT NULL DEFAULT '',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    customer_id           UUID,
    subscriber_id         UUID,
    account_id            UUID,

    case_type             VARCHAR(100) NOT NULL
                              CHECK (case_type IN ('USAGE_ABUSE','IDENTITY_FRAUD','PAYMENT_FRAUD','ROAMING_FRAUD','INTERNAL','ACCOUNT_TAKEOVER','SIM_SWAP_FRAUD','SUBSCRIPTION_FRAUD')),
    status                VARCHAR(50)  NOT NULL DEFAULT 'OPEN'
                              CHECK (status IN ('OPEN','INVESTIGATING','ESCALATED','RESOLVED','FALSE_POSITIVE','CLOSED')),

    risk_score            INT          NOT NULL DEFAULT 50 CHECK (risk_score BETWEEN 0 AND 100),
    risk_level            VARCHAR(20)  NOT NULL DEFAULT 'MEDIUM'
                              CHECK (risk_level IN ('CRITICAL','HIGH','MEDIUM','LOW','CLEAR')),
    priority              VARCHAR(10)  NOT NULL DEFAULT 'P3'
                              CHECK (priority IN ('P1','P2','P3','P4')),

    description           TEXT,
    evidence_summary      JSONB,
    recommended_action    VARCHAR(255),  -- AI recommendation — NOT a direct action
    assigned_to           VARCHAR(255),
    resolution_notes      TEXT,

    -- Mandatory schema baseline (Appendix A)
    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    source_system         VARCHAR(255),
    trace_id              VARCHAR(255),
    evidence_id           VARCHAR(255),

    detected_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    resolved_at           TIMESTAMPTZ,
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMPTZ,  -- Soft delete only (Class B)
    deleted_by            VARCHAR(255)
);

COMMENT ON TABLE fraud.cases IS
    'owner:fraud-risk | class:B | data_residency:required | state_machine:OPEN→INVESTIGATING→ESCALATED→RESOLVED/FALSE_POSITIVE→CLOSED';

COMMENT ON COLUMN fraud.cases.recommended_action IS
    'ZN-ADR AI Guardrail: This is a recommendation only. No AI service directly executes suspensions, refunds, or KYC changes.';

CREATE INDEX IF NOT EXISTS idx_fraud_tenant     ON fraud.cases (tenant_id, status, detected_at DESC);
CREATE INDEX IF NOT EXISTS idx_fraud_customer   ON fraud.cases (tenant_id, customer_id, status);
CREATE INDEX IF NOT EXISTS idx_fraud_severity   ON fraud.cases (tenant_id, risk_level, status);
CREATE INDEX IF NOT EXISTS idx_fraud_priority   ON fraud.cases (tenant_id, priority, status);
CREATE INDEX IF NOT EXISTS idx_fraud_case_type  ON fraud.cases (tenant_id, case_type, status);

-- ─── Risk Signals — Class B (append-mostly) ───────────────────────────────────

CREATE TABLE IF NOT EXISTS fraud.risk_signals (
    signal_id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    fraud_case_id         UUID         REFERENCES fraud.cases(fraud_case_id),
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    signal_source         VARCHAR(100) NOT NULL
                              CHECK (signal_source IN ('USAGE_ANOMALY','VELOCITY_CHECK','AI_MODEL','RULE_ENGINE','MANUAL','EXTERNAL_FEED','PAYMENT_PATTERN','SIM_SWAP_ALERT')),
    signal_type           VARCHAR(100) NOT NULL,
    signal_score          INT          NOT NULL DEFAULT 0 CHECK (signal_score BETWEEN 0 AND 100),

    -- AI guardrail metadata (ZN-ADR AI Guardrail)
    model_id              VARCHAR(255),
    model_version         VARCHAR(100),
    model_confidence      NUMERIC(5,4),
    model_explanation     TEXT,

    raw_signal            JSONB        NOT NULL,
    correlation_id        VARCHAR(255),
    evidence_id           VARCHAR(255),
    detected_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE fraud.risk_signals IS
    'owner:fraud-risk | class:B | data_residency:required | append_mostly:true';

COMMENT ON COLUMN fraud.risk_signals.model_id IS
    'AI guardrail: every AI-generated signal must record model_id, model_version, confidence, and explanation.';

CREATE INDEX IF NOT EXISTS idx_risk_signals_case   ON fraud.risk_signals (fraud_case_id, detected_at DESC);
CREATE INDEX IF NOT EXISTS idx_risk_signals_tenant ON fraud.risk_signals (tenant_id, detected_at DESC);

-- ─── Fraud Rules — Class B ────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS fraud.fraud_rules (
    rule_id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    name                  VARCHAR(255) NOT NULL,
    description           TEXT,
    rule_type             VARCHAR(50)  NOT NULL
                              CHECK (rule_type IN ('VELOCITY','THRESHOLD','PATTERN','GEOFENCE','BLACKLIST')),
    status                VARCHAR(50)  NOT NULL DEFAULT 'DRAFT'
                              CHECK (status IN ('DRAFT','ACTIVE','DISABLED','ARCHIVED')),

    config_json           JSONB        NOT NULL,
    output_score          INT          NOT NULL DEFAULT 50 CHECK (output_score BETWEEN 0 AND 100),
    output_type           VARCHAR(100) NOT NULL DEFAULT '',

    correlation_id        VARCHAR(255),
    evidence_id           VARCHAR(255),

    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(255),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by            VARCHAR(255),
    deleted_at            TIMESTAMPTZ,
    deleted_by            VARCHAR(255)
);

COMMENT ON TABLE fraud.fraud_rules IS
    'owner:fraud-risk | class:B | data_residency:required | state_machine:DRAFT→ACTIVE→DISABLED→ARCHIVED';

CREATE INDEX IF NOT EXISTS idx_fraud_rules_tenant ON fraud.fraud_rules (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_fraud_rules_active ON fraud.fraud_rules (tenant_id) WHERE status = 'ACTIVE';

-- ─── Outbox ───────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS fraud.outbox (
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

COMMENT ON TABLE fraud.outbox IS
    'owner:fraud-risk | class:B | data_residency:required | pattern:transactional_outbox';

CREATE INDEX IF NOT EXISTS idx_fraud_outbox_pending ON fraud.outbox (created_at ASC) WHERE status = 'PENDING';

-- ─── Idempotency Store ────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS fraud.idempotency (
    idempotency_key  VARCHAR(255) PRIMARY KEY,
    tenant_id        UUID         NOT NULL,
    request_hash     VARCHAR(255) NOT NULL,
    response_json    JSONB        NOT NULL,
    status_code      INT          NOT NULL,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    expires_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW() + INTERVAL '24 hours'
);

COMMENT ON TABLE fraud.idempotency IS
    'owner:fraud-risk | class:B | purpose:request_deduplication_per_P1-4';

CREATE INDEX IF NOT EXISTS idx_idempotency_tenant ON fraud.idempotency (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_idempotency_expiry ON fraud.idempotency (expires_at) WHERE expires_at < NOW();
