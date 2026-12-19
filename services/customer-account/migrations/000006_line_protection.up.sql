-- Line protection (D08, backend #196): the FCC SIM-change and port-out
-- protections for US wireless lines.
--
-- line_protections: one active row per line (tenant + MSISDN). Two independent
-- locks the customer chooses (never set for everyone): the port-out lock and
-- the SIM-change lock, each with who changed it, when and why. The transfer PIN
-- used to validate port-outs is stored only as a bcrypt hash.
--
-- protection_requests: every port-out validation and SIM-change check asked,
-- and the answer. A request ZoikoNex cannot decide safely (a number it does not
-- hold, a line with no PIN yet) is held and stays OPEN until an agent resolves
-- it. The PIN and account number given by a gaining carrier are never stored.
--
-- Data class B (operational truth): state-controlled, soft delete only.

CREATE TABLE IF NOT EXISTS customer.line_protections (
    protection_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    account_id             UUID         NOT NULL REFERENCES customer.accounts(account_id) ON DELETE RESTRICT,
    msisdn                 VARCHAR(15)  NOT NULL,
    pin_hash               TEXT,
    pin_set_at             TIMESTAMP WITH TIME ZONE,
    port_out_locked        BOOLEAN      NOT NULL DEFAULT FALSE,
    port_lock_changed_at   TIMESTAMP WITH TIME ZONE,
    port_lock_changed_by   VARCHAR(255),
    port_lock_reason       VARCHAR(500),
    sim_change_locked      BOOLEAN      NOT NULL DEFAULT FALSE,
    sim_lock_changed_at    TIMESTAMP WITH TIME ZONE,
    sim_lock_changed_by    VARCHAR(255),
    sim_lock_reason        VARCHAR(500),
    country_code           CHAR(2)      NOT NULL DEFAULT 'US',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by             VARCHAR(255),
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(255),
    deleted_at             TIMESTAMP WITH TIME ZONE,
    deleted_by             VARCHAR(255),
    correlation_id         VARCHAR(255),
    causation_id           VARCHAR(255),
    source_system          VARCHAR(100),
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    CONSTRAINT chk_line_protection_status CHECK (status IN ('ACTIVE','RETIRED')),
    CONSTRAINT chk_line_protection_msisdn CHECK (msisdn ~ '^[0-9]{10,15}$')
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_line_protections_line
    ON customer.line_protections (tenant_id, msisdn)
    WHERE status = 'ACTIVE' AND deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_line_protections_account
    ON customer.line_protections (tenant_id, account_id);

CREATE TABLE IF NOT EXISTS customer.protection_requests (
    request_id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID,
    protection_id          UUID         REFERENCES customer.line_protections(protection_id) ON DELETE RESTRICT,
    request_type           VARCHAR(20)  NOT NULL,
    msisdn                 VARCHAR(15)  NOT NULL,
    connector_id           UUID,
    answered_code          VARCHAR(20)  NOT NULL,
    reason                 VARCHAR(50)  NOT NULL,
    review_status          VARCHAR(20)  NOT NULL DEFAULT 'NONE',
    resolved_at            TIMESTAMP WITH TIME ZONE,
    resolved_by            VARCHAR(255),
    resolution_note        VARCHAR(1000),
    country_code           CHAR(2)      NOT NULL DEFAULT 'US',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'ANSWERED',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by             VARCHAR(255),
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(255),
    deleted_at             TIMESTAMP WITH TIME ZONE,
    deleted_by             VARCHAR(255),
    correlation_id         VARCHAR(255),
    causation_id           VARCHAR(255),
    source_system          VARCHAR(100),
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    CONSTRAINT chk_protection_request_type   CHECK (request_type IN ('PORT_OUT','SIM_CHANGE')),
    CONSTRAINT chk_protection_request_review CHECK (review_status IN ('NONE','OPEN','RESOLVED')),
    CONSTRAINT chk_protection_request_status CHECK (status IN ('ANSWERED'))
);

CREATE INDEX IF NOT EXISTS idx_protection_requests_line
    ON customer.protection_requests (tenant_id, msisdn, request_type, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_protection_requests_open
    ON customer.protection_requests (tenant_id, created_at)
    WHERE review_status = 'OPEN';

-- protection_measures: the SIM-change and port-out protection measures a
-- provider has deployed, with the dates they took effect and were retired
-- (47 CFR 64.2010(h)(8) keeps "measures deployed and the dates they changed").
-- Entered by an authorised person; never inferred. A measure is retired, not
-- deleted, so the history stays whole.
CREATE TABLE IF NOT EXISTS customer.protection_measures (
    measure_id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID,
    name                   VARCHAR(200) NOT NULL,
    description            VARCHAR(2000) NOT NULL,
    applies_to             VARCHAR(20)  NOT NULL,
    deployed_at            TIMESTAMP WITH TIME ZONE NOT NULL,
    retired_at             TIMESTAMP WITH TIME ZONE,
    retirement_reason      VARCHAR(1000),
    country_code           CHAR(2)      NOT NULL DEFAULT 'US',
    jurisdiction_code      VARCHAR(50)  NOT NULL DEFAULT 'US',
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    status                 VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE',
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by             VARCHAR(255),
    updated_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(255),
    deleted_at             TIMESTAMP WITH TIME ZONE,
    deleted_by             VARCHAR(255),
    correlation_id         VARCHAR(255),
    causation_id           VARCHAR(255),
    source_system          VARCHAR(100),
    trace_id               VARCHAR(255),
    evidence_id            VARCHAR(255),
    CONSTRAINT chk_protection_measure_applies CHECK (applies_to IN ('SIM_CHANGE','PORT_OUT','BOTH')),
    CONSTRAINT chk_protection_measure_status  CHECK (status IN ('ACTIVE','RETIRED')),
    CONSTRAINT chk_protection_measure_dates   CHECK (retired_at IS NULL OR retired_at >= deployed_at)
);

CREATE INDEX IF NOT EXISTS idx_protection_measures_tenant
    ON customer.protection_measures (tenant_id, deployed_at);

COMMENT ON TABLE customer.line_protections IS
    'owner:customer-account | class:B | data_residency:required';
COMMENT ON TABLE customer.protection_requests IS
    'owner:customer-account | class:B | data_residency:required';
COMMENT ON TABLE customer.protection_measures IS
    'owner:customer-account | class:B | data_residency:required';
