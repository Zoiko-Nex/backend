DROP INDEX IF EXISTS dunning.idx_missed_payment_steps_untold;
ALTER TABLE dunning.missed_payment_steps
    DROP COLUMN IF EXISTS notice_message_id,
    DROP COLUMN IF EXISTS notice_status,
    DROP COLUMN IF EXISTS notice_reason;
ALTER TABLE dunning.missed_payments
    DROP CONSTRAINT IF EXISTS chk_missed_warn_day,
    DROP CONSTRAINT IF EXISTS chk_missed_warned_how,
    DROP COLUMN IF EXISTS warn_day,
    DROP COLUMN IF EXISTS warned_on,
    DROP COLUMN IF EXISTS warning_round,
    DROP COLUMN IF EXISTS warning_message_id,
    DROP COLUMN IF EXISTS warning_status,
    DROP COLUMN IF EXISTS warning_reason,
    DROP COLUMN IF EXISTS warned_by,
    DROP COLUMN IF EXISTS warned_how;
ALTER TABLE dunning.missed_payment_settings
    DROP CONSTRAINT IF EXISTS chk_missed_settings_warn_day,
    DROP COLUMN IF EXISTS warn_day;
