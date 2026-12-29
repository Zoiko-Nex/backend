-- Changes to a line that billing has taken over from ordering (closure item 15),
-- so one is applied once, and an older one that arrives late undoes nothing.
CREATE TABLE IF NOT EXISTS billing.line_actions_applied (
    line_action_id         UUID         PRIMARY KEY,
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    subscription_id        UUID         NOT NULL REFERENCES billing.subscriptions(subscription_id) ON DELETE RESTRICT,
    kind                   VARCHAR(20)  NOT NULL CHECK (kind IN ('SUSPEND','RESUME','CHANGE_PLAN','TURN_OFF')),
    finished_at            TIMESTAMPTZ  NOT NULL,
    status                 VARCHAR(20)  NOT NULL CHECK (status IN ('APPLIED','NOTHING_TO_DO')),
    country_code           VARCHAR(3)   NOT NULL DEFAULT '',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT '',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by             VARCHAR(255) NOT NULL,
    updated_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_by             VARCHAR(255) NOT NULL,
    deleted_at             TIMESTAMPTZ,
    deleted_by             VARCHAR(255),
    correlation_id         TEXT         NOT NULL DEFAULT '',
    causation_id           TEXT         NOT NULL DEFAULT '',
    trace_id               TEXT         NOT NULL DEFAULT '',
    source_system          VARCHAR(100) NOT NULL DEFAULT 'ORDERING',
    evidence_id            TEXT         NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_line_actions_applied_plan ON billing.line_actions_applied (tenant_id, subscription_id, finished_at);
COMMENT ON TABLE billing.line_actions_applied IS
    'owner:billing-invoice | class:B | line changes taken over from ordering | data_residency:required';
