-- Dropping the column would make a solo registration look independent, so the
-- rollback is refused while any registration used the override.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'integration'
                 AND table_name = 'integration_mapping_versions'
                 AND column_name = 'registration_override_reason') THEN
        IF EXISTS (SELECT 1 FROM integration.integration_mapping_versions
                   WHERE registration_override_reason IS NOT NULL) THEN
            RAISE EXCEPTION 'mappings were registered with a super-admin override; keep 000035 or record those reasons elsewhere first';
        END IF;
    END IF;
END $$;

ALTER TABLE integration.integration_mapping_versions
    DROP COLUMN IF EXISTS registration_override_reason;
