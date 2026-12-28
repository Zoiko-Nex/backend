-- A line is suspended only after its customer was warned (closure items #6 and
-- #20). The wording, the sending and its log are customer-account's.
ALTER TABLE dunning.missed_payment_settings
    ADD COLUMN IF NOT EXISTS warn_day INT NOT NULL DEFAULT 1,
    ADD CONSTRAINT chk_missed_settings_warn_day CHECK (warn_day >= 0 AND warn_day < suspend_day);

ALTER TABLE dunning.missed_payments
    ADD COLUMN IF NOT EXISTS warn_day           INT          NOT NULL DEFAULT 1,
    -- The day the customer was warned; empty until then.
    ADD COLUMN IF NOT EXISTS warned_on          DATE,
    -- Goes up when an earlier warning no longer counts and a new one is needed.
    ADD COLUMN IF NOT EXISTS warning_round      INT          NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS warning_message_id VARCHAR(64)  NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS warning_status     VARCHAR(20)  NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS warning_reason     VARCHAR(50)  NOT NULL DEFAULT '',
    -- A person who warned the customer another way, and how.
    ADD COLUMN IF NOT EXISTS warned_by          VARCHAR(255) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS warned_how         TEXT         NOT NULL DEFAULT '',
    ADD CONSTRAINT chk_missed_warn_day CHECK (warn_day >= 0 AND warn_day < suspend_day),
    ADD CONSTRAINT chk_missed_warned_how CHECK ((warned_by = '') = (warned_how = ''));

-- What the customer was told about a finished step.
ALTER TABLE dunning.missed_payment_steps
    ADD COLUMN IF NOT EXISTS notice_message_id VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS notice_status     VARCHAR(20) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS notice_reason     VARCHAR(50) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_missed_payment_steps_untold ON dunning.missed_payment_steps (tenant_id, done_at)
    WHERE status = 'DONE' AND notice_status <> 'ACCEPTED';
