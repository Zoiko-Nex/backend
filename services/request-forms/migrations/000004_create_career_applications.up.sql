-- Career Applications — Primary Schema
-- Service: request-forms | Public careers / job application form
-- Depends on: 000001 (request_forms schema must already exist)
--
-- The résumé is stored inline as BYTEA (see résumé-handling decision). Files are
-- capped at 10MB by the application layer; this keeps the service self-contained
-- with no external blob storage.

CREATE TABLE IF NOT EXISTS request_forms.career_applications (
    career_application_id UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    full_name             VARCHAR(255) NOT NULL,
    email                 VARCHAR(320) NOT NULL,
    phone                 VARCHAR(50),
    linkedin_url          VARCHAR(500),
    portfolio_url         VARCHAR(500),
    experience            TEXT,
    motivation            TEXT,

    -- Résumé stored inline (persist-first: never lost on a mail failure).
    resume_filename       VARCHAR(255) NOT NULL,
    resume_content_type   VARCHAR(120) NOT NULL,
    resume_size           BIGINT       NOT NULL,
    resume_data           BYTEA        NOT NULL,

    consent               BOOLEAN      NOT NULL DEFAULT FALSE,
    source_page           VARCHAR(255),
    correlation_id        VARCHAR(255),

    -- Admin-notification delivery tracking.
    -- PENDING  = saved, notification not yet attempted
    -- SENT     = admin notification delivered
    -- NOT_SENT = delivery attempted and failed (see mail_error)
    mail_status           VARCHAR(20)  NOT NULL DEFAULT 'PENDING'
                              CHECK (mail_status IN ('PENDING','SENT','NOT_SENT')),
    mail_error            TEXT,
    mailed_at             TIMESTAMPTZ,

    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE request_forms.career_applications IS
    'owner:request-forms | class:C | public job application capture (résumé stored inline as BYTEA)';

COMMENT ON COLUMN request_forms.career_applications.resume_data IS
    'Raw résumé bytes (PDF/DOC/DOCX), capped at 10MB by the application layer.';
COMMENT ON COLUMN request_forms.career_applications.consent IS
    'Whether the applicant agreed to recruitment data processing per the Privacy Policy.';
COMMENT ON COLUMN request_forms.career_applications.mail_status IS
    'PENDING | SENT | NOT_SENT — whether the admin notification was delivered.';
COMMENT ON COLUMN request_forms.career_applications.mail_error IS
    'When mail_status = NOT_SENT, the reason the admin notification could not be delivered.';

CREATE INDEX IF NOT EXISTS idx_career_applications_created
    ON request_forms.career_applications (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_career_applications_mail_status
    ON request_forms.career_applications (mail_status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_career_applications_email
    ON request_forms.career_applications (email, created_at DESC);
