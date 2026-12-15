-- Restoring the strict constraint fails while any overridden activation
-- exists; such rows must be reviewed by hand before rolling back.
ALTER TABLE integration.connector_activations
    DROP CONSTRAINT IF EXISTS chk_maker_is_not_checker;
ALTER TABLE integration.connector_activations
    ADD CONSTRAINT chk_maker_is_not_checker CHECK (
        checker_identity IS NULL OR LOWER(checker_identity) <> LOWER(maker_identity)
    );

ALTER TABLE integration.connector_activation_approvals
    DROP COLUMN IF EXISTS override_reason;

ALTER TABLE integration.connector_activations
    DROP COLUMN IF EXISTS checker_override_reason,
    DROP COLUMN IF EXISTS qualification_override_reason;
