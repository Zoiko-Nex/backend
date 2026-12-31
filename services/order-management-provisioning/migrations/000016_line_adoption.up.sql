-- Lines that were live at the carrier before ZoikoNex (issue #193). They are
-- recorded as they are: nothing is sent to the carrier, no order or payment is
-- made up and nothing is charged. A batch is one carrier line report with the
-- outcome of every line; adopting it writes the SIM records and one
-- adopted_lines row per line, which stands where an order activation would.
CREATE TABLE IF NOT EXISTS ordering.line_adoption_batches (
    batch_id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,

    source_account         VARCHAR(100) NOT NULL,
    report_path            VARCHAR(500) NOT NULL,
    report_date            DATE         NOT NULL,
    report_sha256          CHAR(64)     NOT NULL,

    total_lines            INT          NOT NULL CHECK (total_lines > 0),
    adopt_active           INT          NOT NULL DEFAULT 0,
    adopt_suspended        INT          NOT NULL DEFAULT 0,
    already_held           INT          NOT NULL DEFAULT 0,
    deactivated            INT          NOT NULL DEFAULT 0,
    exceptions             INT          NOT NULL DEFAULT 0,
    open_exceptions        INT          NOT NULL DEFAULT 0,
    -- Lines ZoikoNex holds as live that the report does not list.
    not_on_report          INT          NOT NULL DEFAULT 0,
    -- Against the brand's report before this one; null for the first.
    lines_new              INT,
    lines_gone             INT,
    lines_changed          INT,

    status                 VARCHAR(20)  NOT NULL DEFAULT 'STAGED'
                               CHECK (status IN ('STAGED','ADOPTED','REPLACED','REJECTED','UNDONE')),
    decided_by             VARCHAR(255),
    decided_at             TIMESTAMPTZ,
    decision_note          TEXT         NOT NULL DEFAULT '',
    undone_by              VARCHAR(255),
    undone_at              TIMESTAMPTZ,
    undo_note              TEXT         NOT NULL DEFAULT '',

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
    source_system          VARCHAR(100) NOT NULL DEFAULT 'LINE_ADOPTION',
    evidence_id            TEXT         NOT NULL DEFAULT '',
    -- Every line of the report is accounted for.
    CONSTRAINT chk_line_adoption_totals
        CHECK (adopt_active + adopt_suspended + already_held + deactivated + exceptions = total_lines),
    CONSTRAINT chk_line_adoption_open CHECK (open_exceptions BETWEEN 0 AND exceptions),
    CONSTRAINT chk_line_adoption_adopted CHECK (status NOT IN ('ADOPTED','UNDONE')
        OR (open_exceptions = 0 AND decided_by IS NOT NULL AND decision_note <> '' AND evidence_id <> '')),
    CONSTRAINT chk_line_adoption_undone CHECK (status <> 'UNDONE' OR (undone_by IS NOT NULL AND undo_note <> ''))
);
-- One report under review at a time per brand.
CREATE UNIQUE INDEX IF NOT EXISTS uq_line_adoption_open ON ordering.line_adoption_batches (tenant_id, brand_id) WHERE status = 'STAGED';
CREATE INDEX IF NOT EXISTS idx_line_adoption_brand ON ordering.line_adoption_batches (tenant_id, brand_id, created_at DESC);
COMMENT ON TABLE ordering.line_adoption_batches IS
    'owner:order-management-provisioning | class:B | issue #193 carrier line reports checked for adoption | data_residency:required';

CREATE TABLE IF NOT EXISTS ordering.line_adoption_rows (
    row_id                 UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id               UUID         NOT NULL REFERENCES ordering.line_adoption_batches (batch_id),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    row_number             INT          NOT NULL CHECK (row_number > 0),

    -- The report, in the carrier's own values.
    msisdn                 TEXT         NOT NULL DEFAULT '',
    iccid                  TEXT         NOT NULL DEFAULT '',
    report_state           TEXT         NOT NULL DEFAULT '',
    billing_code           TEXT         NOT NULL DEFAULT '',
    bundle_id              TEXT         NOT NULL DEFAULT '',
    activation_date        TEXT         NOT NULL DEFAULT '',

    -- The carrier's record of the line, read by ICCID.
    carrier_state          VARCHAR(20)  NOT NULL DEFAULT '',
    carrier_msisdn_last4   VARCHAR(4)   NOT NULL DEFAULT '',
    plan_reference         TEXT         NOT NULL DEFAULT '',
    checked_at             TIMESTAMPTZ,

    -- What staff said: whose line it is and, where it cannot be told, what it is.
    customer_id            UUID,
    account_id             UUID,
    product_id             UUID,
    sim_type               VARCHAR(10)  NOT NULL DEFAULT '' CHECK (sim_type IN ('','PHYSICAL','ESIM')),
    answer                 TEXT         NOT NULL DEFAULT '',
    answered_reason        VARCHAR(40)  NOT NULL DEFAULT '',
    answered_by            VARCHAR(255) NOT NULL DEFAULT '',
    answered_at            TIMESTAMPTZ,

    outcome                VARCHAR(20)  NOT NULL
                               CHECK (outcome IN ('ADOPT_ACTIVE','ADOPT_SUSPENDED','ALREADY_HELD','DEACTIVATED','EXCEPTION')),
    reason                 VARCHAR(40)  NOT NULL DEFAULT '',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'RECORDED',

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
    source_system          VARCHAR(100) NOT NULL DEFAULT 'LINE_ADOPTION',
    evidence_id            TEXT         NOT NULL DEFAULT '',
    CONSTRAINT uq_line_adoption_row UNIQUE (batch_id, row_number),
    CONSTRAINT chk_line_adoption_reason CHECK ((outcome = 'EXCEPTION') = (reason <> '')),
    CONSTRAINT chk_line_adoption_owner CHECK ((customer_id IS NULL) = (account_id IS NULL)),
    CONSTRAINT chk_line_adoption_ready CHECK (outcome NOT IN ('ADOPT_ACTIVE','ADOPT_SUSPENDED')
        OR (account_id IS NOT NULL AND product_id IS NOT NULL AND sim_type <> '' AND plan_reference <> '' AND checked_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_line_adoption_rows_iccid ON ordering.line_adoption_rows (tenant_id, brand_id, iccid);
COMMENT ON TABLE ordering.line_adoption_rows IS
    'owner:order-management-provisioning | class:B | issue #193 every line of a report with its outcome | data_residency:required';

CREATE TABLE IF NOT EXISTS ordering.adopted_lines (
    adopted_line_id        UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id               UUID         NOT NULL REFERENCES ordering.line_adoption_batches (batch_id),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    sim_id                 UUID         NOT NULL REFERENCES ordering.sim_records (sim_id),
    customer_id            UUID         NOT NULL,
    account_id             UUID         NOT NULL,
    product_id             UUID         NOT NULL,
    plan_reference         TEXT         NOT NULL CHECK (plan_reference <> ''),
    billing_code           TEXT         NOT NULL DEFAULT '',
    -- When the carrier activated it, where the report says.
    activated_on           DATE,
    adopted_state          VARCHAR(20)  NOT NULL CHECK (adopted_state IN ('ACTIVATED','SUSPENDED')),
    report_date            DATE         NOT NULL,
    report_sha256          CHAR(64)     NOT NULL,
    status                 VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','UNDONE')),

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
    source_system          VARCHAR(100) NOT NULL DEFAULT 'LINE_ADOPTION',
    evidence_id            TEXT         NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_adopted_line_sim ON ordering.adopted_lines (tenant_id, sim_id) WHERE status = 'ACTIVE';
CREATE INDEX IF NOT EXISTS idx_adopted_line_batch ON ordering.adopted_lines (batch_id);
COMMENT ON TABLE ordering.adopted_lines IS
    'owner:order-management-provisioning | class:B | issue #193 lines live before ZoikoNex, with their plan and proof | data_residency:required';
