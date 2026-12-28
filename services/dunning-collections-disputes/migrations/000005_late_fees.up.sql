-- What billing answered about a late fee on a missed bill (closure item #61).
-- Billing decides, from the tenant's own fee rules, and keeps the fee itself.
ALTER TABLE dunning.missed_payments
    ADD COLUMN IF NOT EXISTS late_fee_asked_on    DATE,
    ADD COLUMN IF NOT EXISTS late_fee_reason      VARCHAR(50) NOT NULL DEFAULT '', -- why there is none
    ADD COLUMN IF NOT EXISTS late_fee_id          UUID,
    ADD COLUMN IF NOT EXISTS late_fee_minor_units BIGINT      NOT NULL DEFAULT 0 CHECK (late_fee_minor_units >= 0);
