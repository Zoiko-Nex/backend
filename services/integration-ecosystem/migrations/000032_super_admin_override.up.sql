-- Super-admin override (2026-12-15): a super-admin may run every stage of an
-- activation request alone by giving a reason. The reason is stored on the
-- stage it was used for, so a solo run is never indistinguishable from an
-- independent one.
ALTER TABLE integration.connector_activations
    ADD COLUMN IF NOT EXISTS qualification_override_reason VARCHAR(500),
    ADD COLUMN IF NOT EXISTS checker_override_reason       VARCHAR(500);

ALTER TABLE integration.connector_activation_approvals
    ADD COLUMN IF NOT EXISTS override_reason VARCHAR(500);

-- The maker may now also be the checker, but only with a recorded reason.
ALTER TABLE integration.connector_activations
    DROP CONSTRAINT IF EXISTS chk_maker_is_not_checker;
ALTER TABLE integration.connector_activations
    ADD CONSTRAINT chk_maker_is_not_checker CHECK (
        checker_identity IS NULL
        OR LOWER(checker_identity) <> LOWER(maker_identity)
        OR NULLIF(BTRIM(checker_override_reason), '') IS NOT NULL
    );
