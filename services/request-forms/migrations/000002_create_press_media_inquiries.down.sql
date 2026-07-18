-- Press / Media Inquiry — Rollback
-- Leaves the request_forms schema in place (owned by 000001).

DROP INDEX IF EXISTS request_forms.idx_press_media_deadline;
DROP INDEX IF EXISTS request_forms.idx_press_media_mail_status;
DROP INDEX IF EXISTS request_forms.idx_press_media_created;
DROP TABLE IF EXISTS request_forms.press_media_inquiries;
