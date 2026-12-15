-- Integration Ecosystem — mapping and schema versions unique per tenant (#71)
--
-- 000010 declared uq_mapping_version UNIQUE (mapping_name, version) and
-- uq_schema_version UNIQUE (schema_name, version) without tenant_id, although
-- both tables are tenant-owned (tenant_id NOT NULL) and every read is
-- tenant-scoped. The global constraints let one tenant's mapping name and
-- version refuse another tenant's create, which both reveals that the other
-- tenant has that mapping and lets a tenant block another by taking a name
-- first. Two tenants are now free to use the same name and version; within one
-- tenant a name and version is still unique.
--
-- Safe on existing data: rows that satisfied the global constraint satisfy
-- the per-tenant one, so the ADD cannot fail. Both registries are small
-- configuration tables, so the brief lock while the new indexes are built is
-- acceptable. One transaction: either both constraints change or neither does.

BEGIN;

ALTER TABLE integration.integration_mapping_versions
    DROP CONSTRAINT IF EXISTS uq_mapping_version;
ALTER TABLE integration.integration_mapping_versions
    ADD CONSTRAINT uq_mapping_version_per_tenant UNIQUE (tenant_id, mapping_name, version);

ALTER TABLE integration.integration_schema_versions
    DROP CONSTRAINT IF EXISTS uq_schema_version;
ALTER TABLE integration.integration_schema_versions
    ADD CONSTRAINT uq_schema_version_per_tenant UNIQUE (tenant_id, schema_name, version);

COMMENT ON CONSTRAINT uq_mapping_version_per_tenant ON integration.integration_mapping_versions IS
    'owner:integration-ecosystem | #71: a mapping name and version is unique within a tenant, never across tenants.';
COMMENT ON CONSTRAINT uq_schema_version_per_tenant ON integration.integration_schema_versions IS
    'owner:integration-ecosystem | #71: a schema name and version is unique within a tenant, never across tenants.';

COMMIT;
