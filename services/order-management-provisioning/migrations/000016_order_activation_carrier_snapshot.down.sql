-- Removes the issue #230 carrier snapshot (000016) -- but never a VERIFIED one.
--
-- A VERIFIED snapshot is the evidence of what an activation was verified
-- against. Dropping the columns would destroy it, completed activations
-- included, so this rollback refuses while any VERIFIED activation exists, in
-- any status. No archival or preservation mechanism exists; until one is
-- approved and implemented, recovery after the first VERIFIED activation is a
-- roll-forward fix, not this migration.
DO $$
DECLARE
    verified BIGINT;
BEGIN
    SELECT count(*) INTO verified
      FROM ordering.order_activations
     WHERE carrier_verification = 'VERIFIED';
    IF verified > 0 THEN
        RAISE EXCEPTION 'migration 000016 cannot be rolled back: % order activation(s) hold a VERIFIED carrier snapshot, which would be destroyed. Roll forward instead.', verified
            USING ERRCODE = 'restrict_violation';
    END IF;
END
$$;

DROP TRIGGER IF EXISTS trg_order_activation_carrier_snapshot ON ordering.order_activations;
DROP FUNCTION IF EXISTS ordering.order_activation_carrier_snapshot_guard();

ALTER TABLE ordering.order_activations
    DROP CONSTRAINT IF EXISTS chk_order_activation_grandfathered_no_snapshot,
    DROP CONSTRAINT IF EXISTS chk_order_activation_verified_snapshot,
    DROP CONSTRAINT IF EXISTS chk_order_activation_carrier_verification;

ALTER TABLE ordering.order_activations
    DROP COLUMN IF EXISTS carrier_codes_verified_at,
    DROP COLUMN IF EXISTS catalogue_mapping_verified_at,
    DROP COLUMN IF EXISTS catalogue_mapping_fingerprint,
    DROP COLUMN IF EXISTS expected_provider_billing_code,
    DROP COLUMN IF EXISTS expected_provider_plan,
    DROP COLUMN IF EXISTS carrier_verification;
