ALTER TABLE customer.customers
    DROP COLUMN IF EXISTS pii_erasure_key_id,
    DROP COLUMN IF EXISTS erased_at,
    DROP COLUMN IF EXISTS erased_by;
