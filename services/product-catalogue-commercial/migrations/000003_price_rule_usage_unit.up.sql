-- A USAGE_BASED price needs to say what it is a price for. The rule now
-- states a base usage unit (the units usage records are normalised to) and
-- how many of them the price covers, e.g. BYTES x 1048576 for a MiB or
-- SECONDS x 60 for a minute. Rating multiplies; it never guesses a unit.

ALTER TABLE catalogue.price_rules
    ADD COLUMN IF NOT EXISTS usage_unit      VARCHAR(20),
    ADD COLUMN IF NOT EXISTS usage_unit_size BIGINT NOT NULL DEFAULT 1;

ALTER TABLE catalogue.price_rules DROP CONSTRAINT IF EXISTS chk_price_usage_unit;
ALTER TABLE catalogue.price_rules
    ADD CONSTRAINT chk_price_usage_unit
    CHECK (usage_unit IS NULL OR usage_unit IN ('BYTES','SECONDS','UNITS','MESSAGES','CALLS'));

ALTER TABLE catalogue.price_rules DROP CONSTRAINT IF EXISTS chk_price_usage_unit_size;
ALTER TABLE catalogue.price_rules
    ADD CONSTRAINT chk_price_usage_unit_size CHECK (usage_unit_size >= 1);

-- New USAGE_BASED rules must name a unit. NOT VALID: existing rules without
-- one are kept (rating refuses them). Postgres still checks a row when it is
-- updated, so repricing such a rule must set its unit in the same PATCH
-- (usage_unit / usage_unit_size); the API refuses without one.
ALTER TABLE catalogue.price_rules DROP CONSTRAINT IF EXISTS chk_price_usage_based_unit;
ALTER TABLE catalogue.price_rules
    ADD CONSTRAINT chk_price_usage_based_unit
    CHECK (charge_structure <> 'USAGE_BASED' OR usage_unit IS NOT NULL) NOT VALID;
