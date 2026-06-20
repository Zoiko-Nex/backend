-- Rollback Domain 16: AI & Decision Intelligence
-- Architecture Standard: ZN-ADR-004

BEGIN;

DROP TABLE IF EXISTS ai.outbox;
DROP TABLE IF EXISTS ai.recommendations;
DROP SCHEMA IF EXISTS ai;

COMMIT;
