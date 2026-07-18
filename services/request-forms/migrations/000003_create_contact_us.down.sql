-- Contact Us — Rollback
-- Leaves the request_forms schema in place (owned by 000001).

DROP INDEX IF EXISTS request_forms.idx_contact_us_inquiry_type;
DROP INDEX IF EXISTS request_forms.idx_contact_us_mail_status;
DROP INDEX IF EXISTS request_forms.idx_contact_us_created;
DROP TABLE IF EXISTS request_forms.contact_us;
