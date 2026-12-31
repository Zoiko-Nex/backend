-- Carrier snapshot on retail order activations (issue #230).
--
-- A new retail activation is accepted only after Order Management has read the
-- product's verified carrier and billing codes from Product Catalogue and the
-- Integration Ecosystem has confirmed that its own mappings resolve the route's
-- canonical references to exactly those codes. What was verified is stored
-- here, with the activation, and the activation is later sent with those codes
-- so the gateway checks them again before anything reaches the provider. The
-- background worker uses this snapshot; it never needs a caller's token.
--
--   carrier_verification            VERIFIED: checked as above at submission.
--                                   GRANDFATHERED: accepted before this
--                                   migration; completes as it was accepted.
--   expected_provider_plan          the catalogue carrier_code
--   expected_provider_billing_code  the catalogue billing_code
--   catalogue_mapping_fingerprint   the catalogue's mapping fingerprint
--                                   ("sha256:" + 64 hex), identifying the exact
--                                   verified mapping and every sellability fact
--   catalogue_mapping_verified_at   when the catalogue mapping was verified
--   carrier_codes_verified_at       when the gateway confirmed the codes
--
-- Only rows that exist when this migration runs are GRANDFATHERED. The column
-- is added with that default (PostgreSQL records it for existing rows without
-- rewriting the table) and the default is then dropped, so every later insert
-- must state its own value. An insert that states none (an Order Management
-- build older than this migration) is refused with an explicit error and its
-- whole transaction (order, provisioning record, SIM reservation) rolls back:
-- old writers fail closed, never silently. Old reads and updates are
-- unaffected: they name their columns and never touch these.
--
-- DEPLOYMENT: Order Management is replaced, not rolled. Stop every old
-- instance (API and activation worker) before this migration runs and start
-- only the new build after it; see API.INTEGRATION.md §6.5.1.
ALTER TABLE ordering.order_activations
    ADD COLUMN IF NOT EXISTS carrier_verification TEXT DEFAULT 'GRANDFATHERED';
ALTER TABLE ordering.order_activations
    ALTER COLUMN carrier_verification DROP DEFAULT,
    ALTER COLUMN carrier_verification SET NOT NULL;

ALTER TABLE ordering.order_activations
    ADD COLUMN IF NOT EXISTS expected_provider_plan         TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS expected_provider_billing_code TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS catalogue_mapping_fingerprint  TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS catalogue_mapping_verified_at  TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS carrier_codes_verified_at      TIMESTAMP WITH TIME ZONE;

ALTER TABLE ordering.order_activations
    ADD CONSTRAINT chk_order_activation_carrier_verification
        CHECK (carrier_verification IN ('VERIFIED', 'GRANDFATHERED')),
    -- A VERIFIED activation carries its whole snapshot. DXT0001 and DXT0002
    -- are internal SKUs (issue #226), never a provider code.
    ADD CONSTRAINT chk_order_activation_verified_snapshot CHECK (
        carrier_verification <> 'VERIFIED'
        OR (    btrim(expected_provider_plan) <> ''
            AND btrim(expected_provider_billing_code) <> ''
            AND upper(btrim(expected_provider_plan))         NOT IN ('DXT0001', 'DXT0002')
            AND upper(btrim(expected_provider_billing_code)) NOT IN ('DXT0001', 'DXT0002')
            AND catalogue_mapping_fingerprint ~ '^sha256:[0-9a-f]{64}$'
            AND catalogue_mapping_verified_at IS NOT NULL
            AND carrier_codes_verified_at IS NOT NULL)),
    -- A GRANDFATHERED activation was never verified and claims no snapshot.
    ADD CONSTRAINT chk_order_activation_grandfathered_no_snapshot CHECK (
        carrier_verification <> 'GRANDFATHERED'
        OR (    expected_provider_plan = ''
            AND expected_provider_billing_code = ''
            AND catalogue_mapping_fingerprint = ''
            AND catalogue_mapping_verified_at IS NULL
            AND carrier_codes_verified_at IS NULL));

CREATE OR REPLACE FUNCTION ordering.order_activation_carrier_snapshot_guard()
RETURNS TRIGGER AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.carrier_verification IS NULL THEN
            RAISE EXCEPTION 'order_activations insert without carrier snapshot: this Order Management version predates migration 000016 and must not run against it'
                USING ERRCODE = 'check_violation';
        END IF;
        IF NEW.carrier_verification = 'GRANDFATHERED' THEN
            RAISE EXCEPTION 'order_activations: GRANDFATHERED is reserved for activations accepted before migration 000016'
                USING ERRCODE = 'check_violation';
        END IF;
        RETURN NEW;
    END IF;
    IF NEW.carrier_verification           IS DISTINCT FROM OLD.carrier_verification
       OR NEW.expected_provider_plan         IS DISTINCT FROM OLD.expected_provider_plan
       OR NEW.expected_provider_billing_code IS DISTINCT FROM OLD.expected_provider_billing_code
       OR NEW.catalogue_mapping_fingerprint  IS DISTINCT FROM OLD.catalogue_mapping_fingerprint
       OR NEW.catalogue_mapping_verified_at  IS DISTINCT FROM OLD.catalogue_mapping_verified_at
       OR NEW.carrier_codes_verified_at      IS DISTINCT FROM OLD.carrier_codes_verified_at THEN
        RAISE EXCEPTION 'order_activations: the carrier snapshot of activation % is immutable', OLD.activation_id
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_order_activation_carrier_snapshot ON ordering.order_activations;
CREATE TRIGGER trg_order_activation_carrier_snapshot
    BEFORE INSERT OR UPDATE ON ordering.order_activations
    FOR EACH ROW EXECUTE FUNCTION ordering.order_activation_carrier_snapshot_guard();

COMMENT ON COLUMN ordering.order_activations.carrier_verification IS
    'Issue #230: VERIFIED (carrier codes verified at submission, snapshot below) or GRANDFATHERED (accepted before migration 000016).';
COMMENT ON COLUMN ordering.order_activations.catalogue_mapping_fingerprint IS
    'Issue #230: Product Catalogue mapping fingerprint (version 1) the activation was verified against.';
