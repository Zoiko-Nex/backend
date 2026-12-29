DROP TABLE IF EXISTS customer.customer_searches;
DROP FUNCTION IF EXISTS customer.search_log_fixed();
ALTER TABLE customer.parties DROP COLUMN IF EXISTS masked_name;
