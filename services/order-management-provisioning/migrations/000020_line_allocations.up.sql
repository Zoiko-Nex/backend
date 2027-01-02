-- Lines the company group uses itself (issue #193): what each is for and which
-- company and cost center carry it. A line listed here is internal: it is left
-- out of customer figures, and billing holds its bills until someone ends the
-- hold there. The account that holds the line stays on the SIM record.
CREATE TABLE IF NOT EXISTS ordering.line_allocations (
    tenant_id              UUID         NOT NULL,
    sim_id                 UUID         NOT NULL REFERENCES ordering.sim_records (sim_id),
    brand_id               UUID         NOT NULL,
    use_code               VARCHAR(20)  NOT NULL
                               CHECK (use_code IN ('INT-CORP','INT-EXEC','INT-STAFF','INT-BRAND','INT-SUPPORT','INT-QA','INT-DEV','INT-DEMO','INT-UNASSIGNED')),
    company                VARCHAR(200) NOT NULL DEFAULT '',
    cost_center            VARCHAR(100) NOT NULL DEFAULT '',
    assigned_user          VARCHAR(200) NOT NULL DEFAULT '',
    reason                 TEXT         NOT NULL CHECK (btrim(reason) <> ''),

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
    source_system          VARCHAR(100) NOT NULL DEFAULT 'CONSOLE',
    evidence_id            TEXT         NOT NULL DEFAULT '',
    PRIMARY KEY (tenant_id, sim_id)
);
CREATE INDEX IF NOT EXISTS idx_line_allocations_brand ON ordering.line_allocations (tenant_id, brand_id) WHERE deleted_at IS NULL;
COMMENT ON TABLE ordering.line_allocations IS
    'owner:order-management-provisioning | class:B | issue #193 internal lines, their use and who carries them | data_residency:required';
