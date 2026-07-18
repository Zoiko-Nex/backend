-- request-forms — seed data
-- Two illustrative demo requests showing both mail outcomes.
BEGIN;

INSERT INTO request_forms.demo_requests
    (full_name, work_email, organization, job_title, country, operator_type,
     project_requirements, source_page, mail_status, mailed_at)
VALUES
    ('Jordan Mensah', 'jordan@operator.com', 'Acme MVNO', 'CTO',
     'United Kingdom', 'mvno',
     'Migrating a 500k-subscriber base off a legacy BSS.', '/request-a-demo',
     'SENT', NOW())
ON CONFLICT DO NOTHING;

INSERT INTO request_forms.demo_requests
    (full_name, work_email, organization, job_title, country, operator_type,
     project_requirements, source_page, mail_status, mail_error)
VALUES
    ('Priya Nair', 'priya@globaltel.example', 'GlobalTel', 'Head of Product',
     'Singapore', 'mvne',
     'Evaluating real-time charging for a new eSIM launch.', '/request-a-demo',
     'NOT_SENT', 'SMTP is not configured (SMTP_HOST is empty)')
ON CONFLICT DO NOTHING;

COMMIT;
