-- Demo Request (Request-a-Demo) — Primary Schema
-- Service: request-forms | Public marketing lead capture

CREATE SCHEMA IF NOT EXISTS request_forms;

CREATE TABLE IF NOT EXISTS request_forms.demo_requests (
    demo_request_id      UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    full_name            VARCHAR(255) NOT NULL,
    work_email           VARCHAR(320) NOT NULL,
    organization         VARCHAR(255) NOT NULL,
    job_title            VARCHAR(255),
    country              VARCHAR(120) NOT NULL,
    operator_type        VARCHAR(50)  NOT NULL
                             CHECK (operator_type IN (
                                 'tier-1-mno','tier-2-mno','mvne','mvna',
                                 'mvno','enterprise-iot','strategic-partner','other'
                             )),
    project_requirements TEXT,
    source_page          VARCHAR(255),
    correlation_id       VARCHAR(255),

    -- Admin-notification delivery tracking.
    -- PENDING  = saved, notification not yet attempted
    -- SENT     = admin notification delivered
    -- NOT_SENT = delivery attempted and failed (see mail_error)
    mail_status          VARCHAR(20)  NOT NULL DEFAULT 'PENDING'
                             CHECK (mail_status IN ('PENDING','SENT','NOT_SENT')),
    mail_error           TEXT,
    mailed_at            TIMESTAMPTZ,

    created_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE request_forms.demo_requests IS
    'owner:request-forms | class:C | public marketing lead capture';

COMMENT ON COLUMN request_forms.demo_requests.mail_status IS
    'PENDING | SENT | NOT_SENT — whether the admin@zoikonex.com notification was delivered.';
COMMENT ON COLUMN request_forms.demo_requests.mail_error IS
    'When mail_status = NOT_SENT, the reason the admin notification could not be delivered.';

CREATE INDEX IF NOT EXISTS idx_demo_requests_created
    ON request_forms.demo_requests (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_demo_requests_mail_status
    ON request_forms.demo_requests (mail_status, created_at DESC);
