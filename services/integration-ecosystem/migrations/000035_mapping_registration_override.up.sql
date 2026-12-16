-- Super-admin override for mapping registration (2026-12-16): a super-admin may
-- register a mapping they wrote, with a reason. The reason is stored so a solo
-- registration is never indistinguishable from an independent one (as 000032
-- does for activation).
ALTER TABLE integration.integration_mapping_versions
    ADD COLUMN IF NOT EXISTS registration_override_reason VARCHAR(500);
