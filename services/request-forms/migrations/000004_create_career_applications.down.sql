-- Career Applications — Rollback
-- Leaves the request_forms schema in place (owned by 000001).

DROP INDEX IF EXISTS request_forms.idx_career_applications_email;
DROP INDEX IF EXISTS request_forms.idx_career_applications_mail_status;
DROP INDEX IF EXISTS request_forms.idx_career_applications_created;
DROP TABLE IF EXISTS request_forms.career_applications;
