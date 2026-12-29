-- Changes to a line in service, asked for on the customer page (closure item
-- 15): suspend, resume, change SIM, change plan, turn off. A row is the request,
-- who made it and on what identity check, and what the carrier answered. It is
-- DONE only on the carrier's own evidence.
CREATE TABLE IF NOT EXISTS ordering.line_actions (
    line_action_id         UUID         PRIMARY KEY,
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    request_key            VARCHAR(255) NOT NULL,
    customer_id            UUID         NOT NULL,
    sim_id                 UUID         NOT NULL,
    kind                   VARCHAR(20)  NOT NULL CHECK (kind IN ('SUSPEND','RESUME','CHANGE_SIM','CHANGE_PLAN','TURN_OFF')),
    reason                 TEXT         NOT NULL CHECK (btrim(reason) <> ''),

    -- The line as it was when the change was asked for.
    msisdn                 TEXT         NOT NULL CHECK (msisdn <> ''),
    iccid                  TEXT         NOT NULL CHECK (iccid <> ''),
    new_sim_id             UUID,
    new_iccid              TEXT         NOT NULL DEFAULT '',
    product_id             UUID,
    price_rule_id          UUID,
    plan_name              TEXT         NOT NULL DEFAULT '',
    plan_reference         TEXT         NOT NULL DEFAULT '',
    -- The monthly plan billing holds for the line; empty when it holds none.
    subscription_id        UUID,

    -- The identity check the change was asked on (customer-account).
    check_id               UUID         NOT NULL,
    check_method           VARCHAR(30)  NOT NULL,

    status                 VARCHAR(20)  NOT NULL DEFAULT 'REQUESTED'
                               CHECK (status IN ('REQUESTED','SENT','NEEDS_ATTENTION','DONE','REFUSED')),
    provider_status        VARCHAR(30)  NOT NULL DEFAULT '',
    provider_reference     TEXT         NOT NULL DEFAULT '',
    confirmed_by           VARCHAR(50)  NOT NULL DEFAULT '',
    note                   TEXT         NOT NULL DEFAULT '',
    checks                 INT          NOT NULL DEFAULT 0,
    next_check_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    deadline_at            TIMESTAMPTZ  NOT NULL,
    sent_at                TIMESTAMPTZ,
    finished_at            TIMESTAMPTZ,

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
    source_system          VARCHAR(100) NOT NULL DEFAULT 'CUSTOMER_PAGE',
    evidence_id            TEXT         NOT NULL DEFAULT '',

    CONSTRAINT uq_line_action_request UNIQUE (tenant_id, request_key),
    CONSTRAINT chk_line_action_sim CHECK ((kind = 'CHANGE_SIM') = (new_sim_id IS NOT NULL)),
    CONSTRAINT chk_line_action_plan CHECK ((kind = 'CHANGE_PLAN') = (product_id IS NOT NULL AND price_rule_id IS NOT NULL AND plan_reference <> '')),
    CONSTRAINT chk_line_action_done CHECK (status <> 'DONE' OR (confirmed_by <> '' AND finished_at IS NOT NULL))
);
-- One change at a time per line.
CREATE UNIQUE INDEX IF NOT EXISTS uq_line_action_open ON ordering.line_actions (tenant_id, sim_id)
    WHERE status IN ('REQUESTED','SENT','NEEDS_ATTENTION');
CREATE INDEX IF NOT EXISTS idx_line_action_customer ON ordering.line_actions (tenant_id, customer_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_line_action_new_sim ON ordering.line_actions (tenant_id, new_sim_id) WHERE new_sim_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_line_action_due ON ordering.line_actions (next_check_at)
    WHERE status IN ('REQUESTED','SENT','NEEDS_ATTENTION');
COMMENT ON TABLE ordering.line_actions IS
    'owner:order-management-provisioning | class:B | changes to a line in service | data_residency:required';
