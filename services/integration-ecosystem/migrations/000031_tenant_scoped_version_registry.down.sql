-- Reverts 000031: restores the global (name, version) uniqueness of 000010.
--
-- Once 000031 is applied, two tenants may legitimately hold the same name and
-- version. Restoring the global constraint would then fail half way, or would
-- need one tenant's rows deleted. Neither is acceptable for tenant-owned data,
-- so the rollback refuses with an explicit error before changing anything, and
-- the transaction leaves the schema at 000031. Resolve the duplicates
-- deliberately (with the owning tenants) before rolling back.
--
-- golang-migrate records a failed down as version 30, dirty, even though the
-- schema is unchanged. After a refusal, run `migrate force 31` to record the
-- true state; the constraints are still the per-tenant ones.

BEGIN;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM integration.integration_mapping_versions
         GROUP BY mapping_name, version HAVING COUNT(*) > 1
    ) THEN
        RAISE EXCEPTION '000031 down refused: integration_mapping_versions has a mapping_name and version used by more than one tenant; the global uq_mapping_version cannot be restored without deleting tenant data';
    END IF;
    IF EXISTS (
        SELECT 1 FROM integration.integration_schema_versions
         GROUP BY schema_name, version HAVING COUNT(*) > 1
    ) THEN
        RAISE EXCEPTION '000031 down refused: integration_schema_versions has a schema_name and version used by more than one tenant; the global uq_schema_version cannot be restored without deleting tenant data';
    END IF;
END
$$;

ALTER TABLE integration.integration_mapping_versions
    DROP CONSTRAINT IF EXISTS uq_mapping_version_per_tenant;
ALTER TABLE integration.integration_mapping_versions
    ADD CONSTRAINT uq_mapping_version UNIQUE (mapping_name, version);

ALTER TABLE integration.integration_schema_versions
    DROP CONSTRAINT IF EXISTS uq_schema_version_per_tenant;
ALTER TABLE integration.integration_schema_versions
    ADD CONSTRAINT uq_schema_version UNIQUE (schema_name, version);

COMMIT;
