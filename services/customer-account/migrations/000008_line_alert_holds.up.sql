-- Safe Connections (47 CFR Part 64 Subpart II; directive ZN-PC-004-F,
-- 24 Dec 2026): while a line has an active alert hold, no ordinary SIM-change
-- or port-out alert (SMS or email) is sent about it, so a line separation is
-- never announced to an alleged abuser. Placed and released only by a trained
-- handler holding customer:safe-connections:manage. The hold carries no case
-- detail: case_ref is an opaque reference to the restricted case record, and
-- nothing about the hold is published as an event (evidence only).
CREATE TABLE IF NOT EXISTS customer.line_alert_holds (
    hold_id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID,
    protection_id          UUID         NOT NULL REFERENCES customer.line_protections (protection_id),
    reason_code            VARCHAR(30)  NOT NULL DEFAULT 'SAFE_CONNECTIONS',
    case_ref               VARCHAR(64),
    placed_at              TIMESTAMP WITH TIME ZONE NOT NULL,
    placed_by              VARCHAR(255) NOT NULL,
    released_at            TIMESTAMP WITH TIME ZONE,
    released_by            VARCHAR(255),
    release_note           VARCHAR(1000),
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
    CONSTRAINT chk_line_alert_hold_reason   CHECK (reason_code IN ('SAFE_CONNECTIONS')),
    CONSTRAINT chk_line_alert_hold_status   CHECK (status IN ('ACTIVE','RELEASED')),
    CONSTRAINT chk_line_alert_hold_released CHECK ((status = 'RELEASED') = (released_at IS NOT NULL)),
    CONSTRAINT chk_line_alert_hold_dates    CHECK (released_at IS NULL OR released_at >= placed_at)
);

-- One active hold per line.
CREATE UNIQUE INDEX IF NOT EXISTS uq_line_alert_holds_active
    ON customer.line_alert_holds (protection_id) WHERE status = 'ACTIVE' AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_line_alert_holds_tenant
    ON customer.line_alert_holds (tenant_id, protection_id);

COMMENT ON TABLE customer.line_alert_holds IS
    'owner:customer-account | class:B | data_residency:required';
