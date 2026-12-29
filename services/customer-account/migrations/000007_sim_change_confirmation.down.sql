ALTER TABLE customer.protection_requests
    DROP COLUMN IF EXISTS confirm_reason,
    DROP COLUMN IF EXISTS confirm_code,
    DROP COLUMN IF EXISTS confirmed_at;
