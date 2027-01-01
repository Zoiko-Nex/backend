-- Lines the company group uses itself, and plans whose bills are held (issue #193).
-- A held plan runs but no bill is made from it; trial bills show what it would
-- be. Internal plans and their bills are left out of customer figures.
CREATE TABLE IF NOT EXISTS billing.internal_lines (
    tenant_id              UUID         NOT NULL,
    -- As on the plan: ordering's id of the line's SIM.
    line_reference         VARCHAR(255) NOT NULL,
    brand_id               UUID         NOT NULL,
    internal               BOOLEAN      NOT NULL,
    changed_at             TIMESTAMPTZ  NOT NULL,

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
    evidence_id            TEXT         NOT NULL DEFAULT '',
    PRIMARY KEY (tenant_id, line_reference)
);
COMMENT ON TABLE billing.internal_lines IS
    'owner:billing-invoice | class:B | lines ordering says are the group''s own | data_residency:required';

ALTER TABLE billing.subscriptions
    ADD COLUMN IF NOT EXISTS internal            BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS billing_hold        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS hold_reason         TEXT    NOT NULL DEFAULT '',
    -- The last day another system billed the line for, where one did.
    ADD COLUMN IF NOT EXISTS billed_elsewhere_to DATE;
