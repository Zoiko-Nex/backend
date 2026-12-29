-- Emailing bills (#61 item 3): how the email of each bill stands.
-- customer-account sends it and keeps the log; this is what it last answered.
CREATE TABLE IF NOT EXISTS billing.bill_emails (
    invoice_id            UUID         PRIMARY KEY REFERENCES billing.invoices(invoice_id) ON DELETE RESTRICT,
    tenant_id             UUID         NOT NULL,
    data_residency_region VARCHAR(50)  NOT NULL,
    message_id            UUID         NOT NULL,
    status                VARCHAR(20)  NOT NULL CHECK (status <> ''),
    reason                VARCHAR(50)  NOT NULL DEFAULT '',
    accepted_at           TIMESTAMPTZ,
    asked_by              VARCHAR(255) NOT NULL CHECK (asked_by <> ''),
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE billing.bill_emails IS 'owner:billing-invoice | class:A | data_residency:required';
COMMENT ON COLUMN billing.bill_emails.accepted_at IS 'When the mail server took it. Whether it arrived is not known.';
