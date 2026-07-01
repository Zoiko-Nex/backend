ALTER TABLE rating.balance_accounts DROP CONSTRAINT IF EXISTS chk_reserved_non_negative;
ALTER TABLE rating.balance_accounts DROP CONSTRAINT IF EXISTS chk_balance_non_negative;
