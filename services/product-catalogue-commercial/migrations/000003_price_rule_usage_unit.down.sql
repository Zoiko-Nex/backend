ALTER TABLE catalogue.price_rules DROP CONSTRAINT IF EXISTS chk_price_usage_based_unit;
ALTER TABLE catalogue.price_rules DROP CONSTRAINT IF EXISTS chk_price_usage_unit_size;
ALTER TABLE catalogue.price_rules DROP CONSTRAINT IF EXISTS chk_price_usage_unit;
ALTER TABLE catalogue.price_rules DROP COLUMN IF EXISTS usage_unit_size;
ALTER TABLE catalogue.price_rules DROP COLUMN IF EXISTS usage_unit;
