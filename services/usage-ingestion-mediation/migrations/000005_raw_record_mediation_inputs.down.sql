ALTER TABLE usage.raw_records
    DROP COLUMN IF EXISTS charging_model,
    DROP COLUMN IF EXISTS catalog_version_id,
    DROP COLUMN IF EXISTS product_id,
    DROP COLUMN IF EXISTS quantity_unit,
    DROP COLUMN IF EXISTS quantity;
