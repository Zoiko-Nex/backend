-- Contact Us — Primary Schema
-- Service: request-forms | Public marketing contact form
-- Depends on: 000001 (request_forms schema must already exist)

CREATE TABLE IF NOT EXISTS request_forms.contact_us (
    contact_us_id  UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    inquiry_type   VARCHAR(50)  NOT NULL
                       CHECK (inquiry_type IN (
                           'sales','support','partnership',
                           'developers','security','press'
                       )),
    full_name      VARCHAR(255) NOT NULL,
    work_email     VARCHAR(320) NOT NULL,
    country        VARCHAR(120) NOT NULL,
    message        TEXT         NOT NULL,
    consent        BOOLEAN      NOT NULL DEFAULT FALSE,
    source_page    VARCHAR(255),
    correlation_id VARCHAR(255),

    -- Admin-notification delivery tracking.
    -- PENDING  = saved, notification not yet attempted
    -- SENT     = admin notification delivered
    -- NOT_SENT = delivery attempted and failed (see mail_error)
    mail_status    VARCHAR(20)  NOT NULL DEFAULT 'PENDING'
                       CHECK (mail_status IN ('PENDING','SENT','NOT_SENT')),
    mail_error     TEXT,
    mailed_at      TIMESTAMPTZ,

    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE request_forms.contact_us IS
    'owner:request-forms | class:C | public marketing contact form';

COMMENT ON COLUMN request_forms.contact_us.inquiry_type IS
    'Routing category slug submitted by the contact form <select>.';
COMMENT ON COLUMN request_forms.contact_us.consent IS
    'Whether the submitter agreed to processing per the Privacy Policy.';
COMMENT ON COLUMN request_forms.contact_us.mail_status IS
    'PENDING | SENT | NOT_SENT — whether the admin notification was delivered.';
COMMENT ON COLUMN request_forms.contact_us.mail_error IS
    'When mail_status = NOT_SENT, the reason the admin notification could not be delivered.';

CREATE INDEX IF NOT EXISTS idx_contact_us_created
    ON request_forms.contact_us (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_contact_us_mail_status
    ON request_forms.contact_us (mail_status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_contact_us_inquiry_type
    ON request_forms.contact_us (inquiry_type, created_at DESC);
