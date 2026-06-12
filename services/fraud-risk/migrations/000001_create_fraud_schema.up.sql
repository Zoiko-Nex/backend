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
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    customer_id           UUID,
    subscriber_id         UUID,
    account_id            UUID,

    case_type             VARCHAR(100) NOT NULL
                              CHECK (case_type IN ('USAGE_ABUSE','IDENTITY_FRAUD','PAYMENT_FRAUD','ROAMING_FRAUD','INTERNAL','ACCOUNT_TAKEOVER')),
    status                VARCHAR(50)  NOT NULL DEFAULT 'OPEN'
                              CHECK (status IN ('OPEN','INVESTIGATING','ESCALATED','RESOLVED','FALSE_POSITIVE','CLOSED')),

    risk_score            INT          NOT NULL DEFAULT 50 CHECK (risk_score BETWEEN 0 AND 100),
    risk_level            VARCHAR(20)  NOT NULL DEFAULT 'MEDIUM'
                              CHECK (risk_level IN ('CRITICAL','HIGH','MEDIUM','LOW','CLEAR')),

    description           TEXT,
    evidence_summary      JSONB,
    recommended_action    VARCHAR(255),  -- AI recommendation — NOT a direct action
    assigned_to           VARCHAR(255),
    resolution_notes      TEXT,

    correlation_id        VARCHAR(255),
    causation_id          VARCHAR(255),
    evidence_id           VARCHAR(255),

    detected_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    resolved_at           TIMESTAMPTZ,
    version               INT          NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE fraud.cases IS
    'owner:fraud-risk | class:B | data_residency:required';

COMMENT ON COLUMN fraud.cases.recommended_action IS
    'ZN-ADR AI Guardrail: This is a recommendation only. No AI service directly executes suspensions, refunds, or KYC changes.';

CREATE INDEX IF NOT EXISTS idx_fraud_tenant     ON fraud.cases (tenant_id, status, detected_at DESC);
CREATE INDEX IF NOT EXISTS idx_fraud_customer   ON fraud.cases (tenant_id, customer_id, status);
CREATE INDEX IF NOT EXISTS idx_fraud_severity   ON fraud.cases (tenant_id, risk_level, status);

-- ─── Risk Signals — Class B (append-mostly) ───────────────────────────────────

CREATE TABLE IF NOT EXISTS fraud.risk_signals (
    signal_id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    fraud_case_id         UUID         REFERENCES fraud.cases(fraud_case_id),
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    signal_source         VARCHAR(100) NOT NULL,  -- 'USAGE_ANOMALY','VELOCITY_CHECK','AI_MODEL','MANUAL'
    signal_type           VARCHAR(100) NOT NULL,
    signal_score          INT          NOT NULL DEFAULT 0 CHECK (signal_score BETWEEN 0 AND 100),

    -- Model metadata (ZN-ADR AI guardrail)
    model_id              VARCHAR(255),
    model_version         VARCHAR(100),
    model_confidence      NUMERIC(5,4),
    model_explanation     TEXT,

    raw_signal            JSONB        NOT NULL,
    correlation_id        VARCHAR(255),
    detected_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE fraud.risk_signals IS
    'owner:fraud-risk | class:B | data_residency:required';

COMMENT ON COLUMN fraud.risk_signals.model_id IS
    'AI guardrail: every AI-generated signal must record model_id, model_version, confidence, and explanation.';

CREATE INDEX IF NOT EXISTS idx_risk_signals_case   ON fraud.risk_signals (fraud_case_id, detected_at DESC);
CREATE INDEX IF NOT EXISTS idx_risk_signals_tenant ON fraud.risk_signals (tenant_id, detected_at DESC);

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
    'owner:fraud-risk | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_fraud_outbox_pending ON fraud.outbox (created_at ASC) WHERE status = 'PENDING';
