-- Demo Request — Rollback Primary Schema

DROP INDEX IF EXISTS marketing.idx_demo_requests_mail_status;
DROP INDEX IF EXISTS marketing.idx_demo_requests_created;
DROP TABLE IF EXISTS marketing.demo_requests;

DROP SCHEMA IF EXISTS marketing;
