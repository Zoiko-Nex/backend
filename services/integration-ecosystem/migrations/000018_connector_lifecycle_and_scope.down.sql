DROP INDEX IF EXISTS integration.idx_connectors_scope;

ALTER TABLE integration.integration_connections DROP COLUMN IF EXISTS scope_type;
ALTER TABLE integration.connectors DROP COLUMN IF EXISTS scope_type;
ALTER TABLE integration.connectors DROP COLUMN IF EXISTS certified_by;
ALTER TABLE integration.connectors DROP COLUMN IF EXISTS certified_at;

-- Any row sitting in one of the states this migration introduced has to land
-- somewhere the old constraint accepts, or the ALTER below fails. The pre-
-- certification states collapse back to DRAFT and the post-active ones to
-- RETIRED, which is what the old vocabulary had for them.
UPDATE integration.connectors
   SET status = 'DRAFT'
 WHERE status IN ('CONTRACTED','SANDBOX','CERTIFIED');

UPDATE integration.connectors
   SET status = 'RETIRED'
 WHERE status IN ('DECOMMISSIONING','ARCHIVED');

ALTER TABLE integration.connectors
    DROP CONSTRAINT IF EXISTS connectors_status_check;

ALTER TABLE integration.connectors
    ADD CONSTRAINT connectors_status_check
    CHECK (status IN ('DRAFT','ACTIVE','SUSPENDED','RETIRED'));
