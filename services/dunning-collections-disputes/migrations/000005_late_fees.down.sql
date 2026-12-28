ALTER TABLE dunning.missed_payments
    DROP COLUMN IF EXISTS late_fee_asked_on,
    DROP COLUMN IF EXISTS late_fee_reason,
    DROP COLUMN IF EXISTS late_fee_id,
    DROP COLUMN IF EXISTS late_fee_minor_units;
