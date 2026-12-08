-- Keep the mediation inputs that arrived with each raw record, so a suspended
-- record can be recycled with its real quantity/unit/product instead of
-- invented values. NULL on rows ingested before this migration: those cannot
-- be recycled automatically and the recycle API says so.
ALTER TABLE usage.raw_records
    ADD COLUMN IF NOT EXISTS quantity           NUMERIC(18,4),
    ADD COLUMN IF NOT EXISTS quantity_unit      VARCHAR(20),
    ADD COLUMN IF NOT EXISTS product_id         UUID,
    ADD COLUMN IF NOT EXISTS catalog_version_id VARCHAR(100),
    ADD COLUMN IF NOT EXISTS charging_model     VARCHAR(20);
