DROP INDEX IF EXISTS integration.idx_external_ids_canonical_active;
DROP INDEX IF EXISTS integration.uq_external_identifier_active;

ALTER TABLE integration.external_identifiers
    ADD CONSTRAINT uq_external_identifier
    UNIQUE (tenant_id, partner_id, external_resource_type, external_id);

ALTER TABLE integration.external_identifiers DROP COLUMN IF EXISTS correlation_id;
ALTER TABLE integration.external_identifiers DROP COLUMN IF EXISTS mapping_version;
ALTER TABLE integration.external_identifiers DROP COLUMN IF EXISTS source_reference;
ALTER TABLE integration.external_identifiers DROP COLUMN IF EXISTS interface_id;
ALTER TABLE integration.external_identifiers DROP COLUMN IF EXISTS connection_id;
ALTER TABLE integration.external_identifiers DROP COLUMN IF EXISTS state;
