-- Dunning, Collections & Disputes — Primary Schema
-- Service: dunning-collections-disputes | Domain 15
-- ADR References: ZN-ADR-007, ZN-ADR-009, ZN-ADR-010, ZN-ADR-011

CREATE SCHEMA IF NOT EXISTS dunning;

-- ─── Dunning Cases — Class A ──────────────────────────────────────────────────
-- Tracks an overdue invoice through dunning → escalation → collections → write-off.
-- Lifecycle: PENDING → NOTIFIED → ESCALATED → COLLECTIONS → RESOLVED | WRITTEN_OFF

CREATE TABLE IF NOT EXISTS dunning.cases (
    dunning_case_id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                  UUID         NOT NULL,
    brand_id                   UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    jurisdiction_code          VARCHAR(50)  NOT NULL DEFAULT '',
    data_residency_region      VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    invoice_id                 UUID         NOT NULL,
    customer_id                UUID,
    account_id                 UUID,

    -- ADR-011: exact money
    overdue_amount_minor_units BIGINT       NOT NULL,
    currency_code              CHAR(3)      NOT NULL,

    status                     VARCHAR(50)  NOT NULL DEFAULT 'PENDING'
                                   CHECK (status IN ('PENDING','NOTIFIED','ESCALATED','COLLECTIONS','RESOLVED','WRITTEN_OFF')),

    notice_count               INT          NOT NULL DEFAULT 0,
    last_notice_sent_at        TIMESTAMPTZ,
    next_action_due_at         TIMESTAMPTZ,
    collections_ref            VARCHAR(255),
    resolved_at                TIMESTAMPTZ,
    resolution_reason          TEXT,
    write_off_journal_id       UUID,

    correlation_id             VARCHAR(255),
    causation_id               VARCHAR(255),
    created_by                 VARCHAR(255) NOT NULL DEFAULT 'SYSTEM',
    updated_by                 VARCHAR(255) NOT NULL DEFAULT 'SYSTEM',
    version                    INT          NOT NULL DEFAULT 1,
    created_at                 TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at                 TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE dunning.cases IS
    'owner:dunning-collections-disputes | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_dunning_cases_tenant   ON dunning.cases (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_dunning_cases_invoice  ON dunning.cases (invoice_id);
CREATE INDEX IF NOT EXISTS idx_dunning_cases_status   ON dunning.cases (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_dunning_cases_customer ON dunning.cases (tenant_id, customer_id);

-- ─── Disputes — Class A ───────────────────────────────────────────────────────
-- Customer-raised disputes against invoices.
-- Lifecycle: OPEN → INVESTIGATING → RESOLVED_IN_FAVOUR | RESOLVED_AGAINST | PARTIALLY_ADJUSTED → CLOSED

CREATE TABLE IF NOT EXISTS dunning.disputes (
    dispute_id                  UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id                   UUID         NOT NULL,
    brand_id                    UUID         NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    data_residency_region       VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',

    invoice_id                  UUID         NOT NULL,
    customer_id                 UUID,
    dunning_case_id             UUID,

    dispute_reason              VARCHAR(100) NOT NULL
                                    CHECK (dispute_reason IN ('INCORRECT_AMOUNT','SERVICE_NOT_RECEIVED','ALREADY_PAID','UNAUTHORIZED_CHARGE','OTHER')),
    description                 TEXT,

    status                      VARCHAR(50)  NOT NULL DEFAULT 'OPEN'
                                    CHECK (status IN ('OPEN','INVESTIGATING','RESOLVED_IN_FAVOUR','RESOLVED_AGAINST','PARTIALLY_ADJUSTED','CLOSED')),

    -- ADR-011: exact money
    disputed_amount_minor_units BIGINT       NOT NULL,
    adjusted_amount_minor_units BIGINT,
    currency_code               CHAR(3)      NOT NULL,

    assigned_to                 VARCHAR(255),
    resolution_notes            TEXT,
    evidence_id                 VARCHAR(255),
    resolved_at                 TIMESTAMPTZ,
    closed_at                   TIMESTAMPTZ,

    correlation_id              VARCHAR(255),
    causation_id                VARCHAR(255),
    created_by                  VARCHAR(255) NOT NULL DEFAULT 'SYSTEM',
    updated_by                  VARCHAR(255) NOT NULL DEFAULT 'SYSTEM',
    version                     INT          NOT NULL DEFAULT 1,
    created_at                  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at                  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE dunning.disputes IS
    'owner:dunning-collections-disputes | class:A | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_disputes_tenant   ON dunning.disputes (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_disputes_invoice  ON dunning.disputes (invoice_id);
CREATE INDEX IF NOT EXISTS idx_disputes_status   ON dunning.disputes (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_disputes_dunning  ON dunning.disputes (dunning_case_id);

-- ─── Outbox — Class B ────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS dunning.outbox (
    id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type VARCHAR(100) NOT NULL,
    aggregate_id   UUID         NOT NULL,
    event_type     VARCHAR(255) NOT NULL,
    payload_json   JSONB        NOT NULL,
    status         VARCHAR(50)  NOT NULL DEFAULT 'PENDING'
                       CHECK (status IN ('PENDING','PROCESSED','FAILED')),
    retry_count    INT          NOT NULL DEFAULT 0,
    last_error     TEXT,
    schema_version VARCHAR(20)  NOT NULL DEFAULT 'v1',
    tenant_id      UUID,
    brand_id       UUID,
    processed_at   TIMESTAMPTZ,
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE dunning.outbox IS
    'owner:dunning-collections-disputes | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_dunning_outbox_pending ON dunning.outbox (created_at ASC) WHERE status = 'PENDING';
