-- Terms & Services — Rollback
-- Leaves the request_forms schema in place (owned by 000001).

DROP INDEX IF EXISTS request_forms.idx_terms_services_review_need;
DROP INDEX IF EXISTS request_forms.idx_terms_services_mail_status;
DROP INDEX IF EXISTS request_forms.idx_terms_services_created;
DROP TABLE IF EXISTS request_forms.terms_services;
