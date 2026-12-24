-- D08 A4: an allowed SIM-change check is rechecked right before the carrier
-- call, because the lock may be turned on in between. The latest recheck is
-- kept on the request; every recheck is also in the Evidence Ledger.
ALTER TABLE customer.protection_requests
    ADD COLUMN IF NOT EXISTS confirmed_at   TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS confirm_code   VARCHAR(20),
    ADD COLUMN IF NOT EXISTS confirm_reason VARCHAR(50);
