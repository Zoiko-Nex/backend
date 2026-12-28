-- Bill write-offs (#60, backend #227). Every write-off is kept here, posted or not.
-- The tenant chooses who may write off. Without a row nobody may.

CREATE TABLE IF NOT EXISTS billing.write_off_settings (
    tenant_id              UUID         PRIMARY KEY,
    approval_mode          VARCHAR(20)  NOT NULL CHECK (approval_mode IN ('SINGLE_AUTHORIZED','DUAL_CONTROL')),
    super_admin_allowed    BOOLEAN      NOT NULL DEFAULT FALSE, -- the platform's super admin may write off, alone
    super_admin_until      TIMESTAMPTZ,                         -- NULL is until the tenant takes it back
    updated_by             VARCHAR(255) NOT NULL,
    reason                 TEXT         NOT NULL,
    version                INT          NOT NULL DEFAULT 1,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK (super_admin_allowed OR super_admin_until IS NULL)
);
COMMENT ON TABLE billing.write_off_settings IS 'owner:billing-invoice | class:B | data_residency:required';

CREATE TABLE IF NOT EXISTS billing.write_offs (
    write_off_id          UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             UUID         NOT NULL,
    brand_id              UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    invoice_id            UUID         NOT NULL REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    invoice_number        VARCHAR(100) NOT NULL,
    reference             VARCHAR(255) NOT NULL, -- the request's Idempotency-Key
    amount_minor_units    BIGINT       NOT NULL CHECK (amount_minor_units > 0),
    currency_code         CHAR(3)      NOT NULL,
    reason                TEXT         NOT NULL CHECK (reason <> ''),
    status                VARCHAR(20)  NOT NULL CHECK (status IN ('PENDING','POSTED','REJECTED')),
    approval_mode         VARCHAR(20)  NOT NULL -- the rule it was asked under
                              CHECK (approval_mode IN ('SINGLE_AUTHORIZED','DUAL_CONTROL','SUPER_ADMIN')),
    requested_by          VARCHAR(255) NOT NULL,
    decided_by            VARCHAR(255) NOT NULL DEFAULT '',
    decided_at            TIMESTAMPTZ,
    decision_note         TEXT         NOT NULL DEFAULT '',
    evidence_id           VARCHAR(255) NOT NULL DEFAULT '',
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK (status = 'PENDING' OR decided_by <> ''),
    CHECK (status <> 'POSTED' OR evidence_id <> ''),
    UNIQUE (tenant_id, reference)
);
COMMENT ON TABLE billing.write_offs IS 'owner:billing-invoice | class:A | data_residency:required';
CREATE UNIQUE INDEX IF NOT EXISTS uq_write_offs_one_pending ON billing.write_offs (tenant_id, invoice_id) WHERE status = 'PENDING';
CREATE INDEX IF NOT EXISTS idx_write_offs_tenant ON billing.write_offs (tenant_id, created_at DESC);
