DROP INDEX IF EXISTS integration.idx_mapping_versions_connector;

ALTER TABLE integration.integration_mapping_versions
    DROP CONSTRAINT IF EXISTS ck_mapping_registration_attributable;

ALTER TABLE integration.integration_mapping_versions DROP COLUMN IF EXISTS connector_id;
ALTER TABLE integration.integration_mapping_versions DROP COLUMN IF EXISTS created_by;
ALTER TABLE integration.integration_mapping_versions DROP COLUMN IF EXISTS registered_at;
ALTER TABLE integration.integration_mapping_versions DROP COLUMN IF EXISTS registered_by;

DROP INDEX IF EXISTS integration.idx_mapping_entries_lookup;
DROP INDEX IF EXISTS integration.uq_mapping_entry_reverse;
DROP INDEX IF EXISTS integration.uq_mapping_entry_forward;
DROP TABLE IF EXISTS integration.integration_mapping_entries;
