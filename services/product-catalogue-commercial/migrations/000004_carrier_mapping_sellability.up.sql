-- Migration: 000004_carrier_mapping_sellability.up.sql
-- Service: product-catalogue-commercial
-- Issue #226: block unmapped carrier-provisioned items (the DriverX Voice Boost
-- add-ons) from sale and provisioning.
--
-- An item is sellable only when four facts are recorded against its carrier
-- mapping:
--   1. carrier proof received  (carrier_proof_*)
--   2. mapping verified        (carrier_mapping_state = 'VERIFIED', mapping_verified_*)
--   3. end-to-end test passed  (e2e_test_result = 'PASSED', e2e_test_*)
--   4. commercial approval     (commercial_approval_ref, commercially_approved_*)
--
-- sellable is a GENERATED column computed from those facts. No API, caller or
-- SQL statement can write it, so sending sellable=true changes nothing.
--
-- carrier_code, billing_code and internal_sku are three separate values, each
-- recorded explicitly. Nothing derives one from another, from the product name
-- or from a SKU sequence. A carrier or billing code equal to the item's own SKU
-- is refused, as are DXT0001 and DXT0002 (internal SKUs, never carrier or
-- billing codes).
--
-- Existing rows. Every product starts UNMAPPED (the column default). Products
-- that existed before this migration and are not ADDON or VAS are then marked
-- EXEMPT_LEGACY and keep selling, so current plans are unaffected. Existing
-- ADDON and VAS products stay UNMAPPED until the four facts are recorded. No
-- product can become EXEMPT_LEGACY after this migration
-- (trg_product_mapping_no_new_exemption), so every new product of any type
-- starts UNMAPPED.

ALTER TABLE catalogue.products
    ADD COLUMN IF NOT EXISTS internal_sku              VARCHAR(64),
    ADD COLUMN IF NOT EXISTS carrier_code              VARCHAR(128),
    ADD COLUMN IF NOT EXISTS billing_code              VARCHAR(128),
    ADD COLUMN IF NOT EXISTS carrier_mapping_state     VARCHAR(20)  NOT NULL DEFAULT 'UNMAPPED',
    ADD COLUMN IF NOT EXISTS carrier_proof_ref         VARCHAR(255),
    ADD COLUMN IF NOT EXISTS carrier_proof_recorded_at TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS carrier_proof_recorded_by VARCHAR(255),
    ADD COLUMN IF NOT EXISTS mapping_verified_at       TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS mapping_verified_by       VARCHAR(255),
    ADD COLUMN IF NOT EXISTS e2e_test_result           VARCHAR(10)  NOT NULL DEFAULT 'NOT_RUN',
    ADD COLUMN IF NOT EXISTS e2e_test_ref              VARCHAR(255),
    ADD COLUMN IF NOT EXISTS e2e_test_recorded_at      TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS e2e_test_recorded_by      VARCHAR(255),
    ADD COLUMN IF NOT EXISTS commercial_approval_ref   VARCHAR(255),
    ADD COLUMN IF NOT EXISTS commercially_approved_at  TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS commercially_approved_by  VARCHAR(255);

-- Existing products other than ADDON and VAS keep selling. Runs before the
-- exemption trigger below exists, which is the only time it can.
UPDATE catalogue.products
   SET carrier_mapping_state = 'EXEMPT_LEGACY'
 WHERE product_type NOT IN ('ADDON', 'VAS');

ALTER TABLE catalogue.products
    ADD COLUMN IF NOT EXISTS sellable BOOLEAN GENERATED ALWAYS AS (
        carrier_mapping_state = 'EXEMPT_LEGACY'
        OR (    carrier_mapping_state = 'VERIFIED'
            AND carrier_code IS NOT NULL
            AND billing_code IS NOT NULL
            AND carrier_proof_ref IS NOT NULL
            AND mapping_verified_at IS NOT NULL
            AND e2e_test_result = 'PASSED'
            AND commercial_approval_ref IS NOT NULL)
    ) STORED;

ALTER TABLE catalogue.products
    ADD CONSTRAINT chk_product_carrier_mapping_state
        CHECK (carrier_mapping_state IN ('UNMAPPED', 'VERIFIED', 'EXEMPT_LEGACY')),
    ADD CONSTRAINT chk_product_e2e_test_result
        CHECK (e2e_test_result IN ('NOT_RUN', 'PASSED', 'FAILED')),
    -- Recorded values are never blank.
    ADD CONSTRAINT chk_product_mapping_values_not_blank CHECK (
            (internal_sku IS NULL OR btrim(internal_sku) <> '')
        AND (carrier_code IS NULL OR btrim(carrier_code) <> '')
        AND (billing_code IS NULL OR btrim(billing_code) <> '')),
    -- DXT0001 and DXT0002 are internal SKUs; they never reach a carrier or a
    -- billing system as a code.
    ADD CONSTRAINT chk_product_codes_not_blocked_sku CHECK (
            upper(btrim(COALESCE(carrier_code, ''))) NOT IN ('DXT0001', 'DXT0002')
        AND upper(btrim(COALESCE(billing_code, ''))) NOT IN ('DXT0001', 'DXT0002')),
    -- A code equal to the item's own SKU was copied from it, not issued.
    ADD CONSTRAINT chk_product_codes_not_internal_sku CHECK (
        internal_sku IS NULL
        OR (    (carrier_code IS NULL OR upper(btrim(carrier_code)) <> upper(btrim(internal_sku)))
            AND (billing_code IS NULL OR upper(btrim(billing_code)) <> upper(btrim(internal_sku))))),
    -- Each recorded fact carries its reference, time and actor.
    ADD CONSTRAINT chk_product_carrier_proof_facts CHECK (
        carrier_proof_ref IS NULL
        OR (carrier_proof_recorded_at IS NOT NULL AND carrier_proof_recorded_by IS NOT NULL)),
    ADD CONSTRAINT chk_product_mapping_verified_facts CHECK (
        carrier_mapping_state <> 'VERIFIED'
        OR (    carrier_code IS NOT NULL
            AND billing_code IS NOT NULL
            AND carrier_proof_ref IS NOT NULL
            AND mapping_verified_at IS NOT NULL
            AND mapping_verified_by IS NOT NULL)),
    ADD CONSTRAINT chk_product_e2e_test_facts CHECK (
        e2e_test_result = 'NOT_RUN'
        OR (e2e_test_ref IS NOT NULL AND e2e_test_recorded_at IS NOT NULL AND e2e_test_recorded_by IS NOT NULL)),
    ADD CONSTRAINT chk_product_commercial_approval_facts CHECK (
        commercial_approval_ref IS NULL
        OR (commercially_approved_at IS NOT NULL AND commercially_approved_by IS NOT NULL));

-- One item per internal SKU within a tenant's brand.
CREATE UNIQUE INDEX IF NOT EXISTS uq_products_internal_sku
    ON catalogue.products (tenant_id, brand_id, upper(btrim(internal_sku)))
    WHERE internal_sku IS NOT NULL;

COMMENT ON COLUMN catalogue.products.internal_sku IS
    'Issue #226: the brand''s own SKU (e.g. DXT0001). Recorded explicitly; never a carrier or billing code.';
COMMENT ON COLUMN catalogue.products.carrier_code IS
    'Issue #226: the carrier''s code for this item, recorded from carrier proof. Never derived from the name or SKU.';
COMMENT ON COLUMN catalogue.products.billing_code IS
    'Issue #226: the billing system''s code for this item. Never derived from the name or SKU.';
COMMENT ON COLUMN catalogue.products.carrier_mapping_state IS
    'Issue #226: UNMAPPED (default), VERIFIED, or EXEMPT_LEGACY (non-ADDON/VAS products that existed before migration 000004 only).';
COMMENT ON COLUMN catalogue.products.sellable IS
    'Issue #226: GENERATED. True only for EXEMPT_LEGACY, or VERIFIED with carrier proof, a passed end-to-end test and commercial approval. Not writable.';

-- No product becomes EXEMPT_LEGACY after this migration.
CREATE OR REPLACE FUNCTION catalogue.product_mapping_no_new_exemption()
RETURNS TRIGGER AS $$
BEGIN
    IF NEW.carrier_mapping_state = 'EXEMPT_LEGACY'
       AND (TG_OP = 'INSERT' OR OLD.carrier_mapping_state IS DISTINCT FROM 'EXEMPT_LEGACY') THEN
        RAISE EXCEPTION 'product %: EXEMPT_LEGACY is reserved for products that existed before migration 000004', NEW.product_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_product_mapping_no_new_exemption
    BEFORE INSERT OR UPDATE OF carrier_mapping_state ON catalogue.products
    FOR EACH ROW EXECUTE FUNCTION catalogue.product_mapping_no_new_exemption();

-- Changing a code or the SKU discards every fact recorded against the old
-- mapping: proof, verification, test and approval apply to the codes they were
-- recorded for, never to new ones.
CREATE OR REPLACE FUNCTION catalogue.product_mapping_change_resets_facts()
RETURNS TRIGGER AS $$
BEGIN
    IF NEW.internal_sku IS DISTINCT FROM OLD.internal_sku
       OR NEW.carrier_code IS DISTINCT FROM OLD.carrier_code
       OR NEW.billing_code IS DISTINCT FROM OLD.billing_code THEN
        IF NEW.carrier_mapping_state <> 'UNMAPPED'
           OR NEW.carrier_proof_ref IS NOT NULL
           OR NEW.mapping_verified_at IS NOT NULL
           OR NEW.e2e_test_result <> 'NOT_RUN'
           OR NEW.commercial_approval_ref IS NOT NULL THEN
            RAISE EXCEPTION 'product %: a changed carrier mapping must start UNMAPPED with no proof, verification, test or approval', NEW.product_id;
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_product_mapping_change_resets_facts
    BEFORE UPDATE ON catalogue.products
    FOR EACH ROW EXECUTE FUNCTION catalogue.product_mapping_change_resets_facts();
