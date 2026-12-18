-- Port-out protection (D08, backend #196). When another carrier asks for one of
-- our numbers, the MVNO-C host asks ZoikoNex to validate the request. The answer
-- is decided here, from the account that owns the line.
--
-- port_out_protections: one active row per line (tenant + MSISDN). The transfer
-- PIN is stored only as a bcrypt hash. The port-out lock is a separate control
-- the customer chooses; it is never set for everyone.
--
-- port_out_validations: every validation asked and the code answered. A request
-- for a number ZoikoNex does not hold, or a line with no PIN yet, is held (6H)
-- and stays OPEN until an agent resolves it. The PIN and account number given by
-- the gaining carrier are never stored.
--
-- Data class B (operational truth): state-controlled, soft delete only.

CREATE TABLE IF NOT EXISTS customer.port_out_protections (
    protection_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    account_id             UUID         NOT NULL REFERENCES customer.accounts(account_id) ON DELETE RESTRICT,
    msisdn                 VARCHAR(15)  NOT NULL,
    pin_hash               TEXT,
    pin_set_at             TIMESTAMP WITH TIME ZONE,
    port_out_locked        BOOLEAN      NOT NULL DEFAULT FALSE,
    lock_changed_at        TIMESTAMP WITH TIME ZONE,
    lock_changed_by        VARCHAR(255),
    lock_reason            VARCHAR(500),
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
    CONSTRAINT chk_port_out_protection_status CHECK (status IN ('ACTIVE','RETIRED')),
    CONSTRAINT chk_port_out_protection_msisdn CHECK (msisdn ~ '^[0-9]{10,15}$')
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_port_out_protections_line
    ON customer.port_out_protections (tenant_id, msisdn)
    WHERE status = 'ACTIVE' AND deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_port_out_protections_account
    ON customer.port_out_protections (tenant_id, account_id);

CREATE TABLE IF NOT EXISTS customer.port_out_validations (
    validation_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID,
    protection_id          UUID         REFERENCES customer.port_out_protections(protection_id) ON DELETE RESTRICT,
    msisdn                 VARCHAR(15)  NOT NULL,
    connector_id           UUID,
    answered_code          VARCHAR(4)   NOT NULL,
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
    CONSTRAINT chk_port_out_validation_review CHECK (review_status IN ('NONE','OPEN','RESOLVED')),
    CONSTRAINT chk_port_out_validation_status CHECK (status IN ('ANSWERED'))
);

CREATE INDEX IF NOT EXISTS idx_port_out_validations_line
    ON customer.port_out_validations (tenant_id, msisdn, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_port_out_validations_open
    ON customer.port_out_validations (tenant_id, created_at)
    WHERE review_status = 'OPEN';

COMMENT ON TABLE customer.port_out_protections IS
    'owner:customer-account | class:B | data_residency:required';
COMMENT ON TABLE customer.port_out_validations IS
    'owner:customer-account | class:B | data_residency:required';
