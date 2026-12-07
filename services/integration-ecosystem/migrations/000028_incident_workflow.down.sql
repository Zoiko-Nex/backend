-- Reverts 000028. Prefer a code-only rollback: the columns are additive and
-- code built for schema 27 ignores them. Dropping them discards who resolved
-- each incident and why.
DROP INDEX IF EXISTS integration.idx_incidents_open_title;
ALTER TABLE integration.incidents DROP CONSTRAINT IF EXISTS ck_incident_resolution_attributable;
ALTER TABLE integration.incidents
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS resolution_note,
    DROP COLUMN IF EXISTS resolved_by,
    DROP COLUMN IF EXISTS owner;
