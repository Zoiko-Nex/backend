-- Reverses 000004_carrier_mapping_sellability.up.sql. Drops the recorded
-- mappings and their proof, verification, test and approval facts.

DROP TRIGGER IF EXISTS trg_product_mapping_change_resets_facts ON catalogue.products;
DROP FUNCTION IF EXISTS catalogue.product_mapping_change_resets_facts();
DROP TRIGGER IF EXISTS trg_product_mapping_no_new_exemption ON catalogue.products;
DROP FUNCTION IF EXISTS catalogue.product_mapping_no_new_exemption();

DROP INDEX IF EXISTS catalogue.uq_products_internal_sku;

ALTER TABLE catalogue.products
    DROP CONSTRAINT IF EXISTS chk_product_commercial_approval_facts,
    DROP CONSTRAINT IF EXISTS chk_product_e2e_test_facts,
    DROP CONSTRAINT IF EXISTS chk_product_mapping_verified_facts,
    DROP CONSTRAINT IF EXISTS chk_product_carrier_proof_facts,
    DROP CONSTRAINT IF EXISTS chk_product_codes_not_internal_sku,
    DROP CONSTRAINT IF EXISTS chk_product_codes_not_blocked_sku,
    DROP CONSTRAINT IF EXISTS chk_product_mapping_values_not_blank,
    DROP CONSTRAINT IF EXISTS chk_product_e2e_test_result,
    DROP CONSTRAINT IF EXISTS chk_product_carrier_mapping_state;

ALTER TABLE catalogue.products
    DROP COLUMN IF EXISTS sellable,
    DROP COLUMN IF EXISTS commercially_approved_by,
    DROP COLUMN IF EXISTS commercially_approved_at,
    DROP COLUMN IF EXISTS commercial_approval_ref,
    DROP COLUMN IF EXISTS e2e_test_recorded_by,
    DROP COLUMN IF EXISTS e2e_test_recorded_at,
    DROP COLUMN IF EXISTS e2e_test_ref,
    DROP COLUMN IF EXISTS e2e_test_result,
    DROP COLUMN IF EXISTS mapping_verified_by,
    DROP COLUMN IF EXISTS mapping_verified_at,
    DROP COLUMN IF EXISTS carrier_proof_recorded_by,
    DROP COLUMN IF EXISTS carrier_proof_recorded_at,
    DROP COLUMN IF EXISTS carrier_proof_ref,
    DROP COLUMN IF EXISTS carrier_mapping_state,
    DROP COLUMN IF EXISTS billing_code,
    DROP COLUMN IF EXISTS carrier_code,
    DROP COLUMN IF EXISTS internal_sku;
