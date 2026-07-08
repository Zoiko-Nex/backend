-- Demo Request — Rollback Primary Schema

DROP INDEX IF EXISTS request_forms.idx_demo_requests_mail_status;
DROP INDEX IF EXISTS request_forms.idx_demo_requests_created;
DROP TABLE IF EXISTS request_forms.demo_requests;

DROP SCHEMA IF EXISTS request_forms;
