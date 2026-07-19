-- Terms & Services — Primary Schema
-- Service: request-forms | Public legal / terms review request form
-- Depends on: 000001 (request_forms schema must already exist)

CREATE TABLE IF NOT EXISTS request_forms.terms_services (
    terms_service_id UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    company          VARCHAR(255) NOT NULL,
    role             VARCHAR(255) NOT NULL,
    email            VARCHAR(320) NOT NULL,
    company_type     VARCHAR(50)  NOT NULL
                         CHECK (company_type IN (
                             'operator','mvno','enterprise'
                         )),
    launch_market    VARCHAR(255),
    review_need      VARCHAR(50)  NOT NULL
                         CHECK (review_need IN (
                             'full','dpa','security'
                         )),
    timeline         VARCHAR(20)
                         CHECK (timeline IS NULL OR timeline IN (
                             'q1','q2','h2'
                         )),
    message          TEXT,
    -- Submission implies consent: the form will not POST unless the submitter
    -- has confirmed the processing notice client-side. Stored for the record.
    consent          BOOLEAN      NOT NULL DEFAULT TRUE,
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

COMMENT ON TABLE request_forms.terms_services IS
    'owner:request-forms | class:C | public legal / terms review request form';

COMMENT ON COLUMN request_forms.terms_services.company_type IS
    'Company category slug submitted by the form <select> (operator | mvno | enterprise).';
COMMENT ON COLUMN request_forms.terms_services.review_need IS
    'Requested review scope slug (full | dpa | security).';
COMMENT ON COLUMN request_forms.terms_services.timeline IS
    'Optional target timeline slug (q1 | q2 | h2).';
COMMENT ON COLUMN request_forms.terms_services.consent IS
    'Whether the submitter agreed to processing per the Privacy Policy (enforced client-side before submit).';
COMMENT ON COLUMN request_forms.terms_services.mail_status IS
    'PENDING | SENT | NOT_SENT — whether the admin notification was delivered.';
COMMENT ON COLUMN request_forms.terms_services.mail_error IS
    'When mail_status = NOT_SENT, the reason the admin notification could not be delivered.';

CREATE INDEX IF NOT EXISTS idx_terms_services_created
    ON request_forms.terms_services (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_terms_services_mail_status
    ON request_forms.terms_services (mail_status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_terms_services_review_need
    ON request_forms.terms_services (review_need, created_at DESC);
