-- A brand's figures of the last month, sent by email to staff the tenant names
-- (issue #114). Only totals are sent, never a customer's own data.
CREATE TABLE IF NOT EXISTS reporting.monthly_mail_settings (
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    brand_name             VARCHAR(200) NOT NULL,
    recipients             TEXT[]       NOT NULL,
    enabled                BOOLEAN      NOT NULL,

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
    source_system          VARCHAR(100) NOT NULL DEFAULT 'reporting-regulatory',
    evidence_id            TEXT         NOT NULL DEFAULT '',
    PRIMARY KEY (tenant_id, brand_id)
);
COMMENT ON TABLE reporting.monthly_mail_settings IS
    'owner:reporting-regulatory | class:B | who gets a brand''s monthly figures | data_residency:required';

-- One row per month and address, so nobody gets a month twice.
CREATE TABLE IF NOT EXISTS reporting.monthly_mails (
    id                     UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    brand_id               UUID         NOT NULL,
    month                  CHAR(7)      NOT NULL,
    recipient              TEXT         NOT NULL,
    status                 VARCHAR(20)  NOT NULL CHECK (status IN ('SENDING', 'SENT', 'FAILED', 'REFUSED', 'UNKNOWN')),
    attempts               INT          NOT NULL DEFAULT 1,
    last_attempt_at        TIMESTAMPTZ  NOT NULL,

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
    source_system          VARCHAR(100) NOT NULL DEFAULT 'reporting-regulatory',
    evidence_id            TEXT         NOT NULL DEFAULT '',
    UNIQUE (tenant_id, brand_id, month, recipient)
);
COMMENT ON TABLE reporting.monthly_mails IS
    'owner:reporting-regulatory | class:B | monthly figures emails and how each went | data_residency:required';
