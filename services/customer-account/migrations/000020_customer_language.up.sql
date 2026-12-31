-- The language a customer asked to be written to in, such as es-US (closure item
-- 23). Empty: the brand's own. A message uses it once the brand has an approved
-- wording in it.
ALTER TABLE customer.customers ADD COLUMN IF NOT EXISTS preferred_locale VARCHAR(10) NOT NULL DEFAULT '';
