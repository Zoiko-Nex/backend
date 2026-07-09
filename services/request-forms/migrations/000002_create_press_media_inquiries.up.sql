-- Press / Media Inquiry — Primary Schema
-- Service: request-forms | Public media relations lead capture
-- Depends on: 000001 (request_forms schema must already exist)

CREATE TABLE IF NOT EXISTS request_forms.press_media_inquiries (
    press_inquiry_id UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    full_name        VARCHAR(255) NOT NULL,
    organization     VARCHAR(255),
    inquiry_type     VARCHAR(50)  NOT NULL
                         CHECK (inquiry_type IN (
                             'Interview Request','Press Release','Data / Statistics',
                             'Executive Quote','Product Briefing'
                         )),
    deadline         TIMESTAMPTZ  NOT NULL,
    details          TEXT         NOT NULL,
    source_page      VARCHAR(255),
    correlation_id   VARCHAR(255),

    -- Admin-notification delivery tracking.
    -- PENDING  = saved, notification not yet attempted
    -- SENT     = admin notification delivered
    -- NOT_SENT = delivery attempted and failed (see mail_error)
    mail_status      VARCHAR(20)  NOT NULL DEFAULT 'PENDING'
                         CHECK (mail_status IN ('PENDING','SENT','NOT_SENT')),
    mail_error       TEXT,
    mailed_at        TIMESTAMPTZ,

    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE request_forms.press_media_inquiries IS
    'owner:request-forms | class:C | public media relations lead capture';

COMMENT ON COLUMN request_forms.press_media_inquiries.deadline IS
    'Journalist-supplied deadline, stored in UTC.';
COMMENT ON COLUMN request_forms.press_media_inquiries.mail_status IS
    'PENDING | SENT | NOT_SENT — whether the admin notification was delivered.';
COMMENT ON COLUMN request_forms.press_media_inquiries.mail_error IS
    'When mail_status = NOT_SENT, the reason the admin notification could not be delivered.';

CREATE INDEX IF NOT EXISTS idx_press_media_created
    ON request_forms.press_media_inquiries (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_press_media_mail_status
    ON request_forms.press_media_inquiries (mail_status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_press_media_deadline
    ON request_forms.press_media_inquiries (deadline);
