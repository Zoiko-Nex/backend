-- Stops when a number change is on record: it cannot be kept without its columns.
ALTER TABLE ordering.line_actions DROP CONSTRAINT IF EXISTS chk_line_action_number;
ALTER TABLE ordering.line_actions DROP CONSTRAINT IF EXISTS line_actions_kind_check;
ALTER TABLE ordering.line_actions ADD CONSTRAINT line_actions_kind_check
    CHECK (kind IN ('SUSPEND','RESUME','CHANGE_SIM','CHANGE_PLAN','TURN_OFF'));
ALTER TABLE ordering.line_actions DROP COLUMN IF EXISTS new_msisdn;
ALTER TABLE ordering.line_actions DROP COLUMN IF EXISTS postal_code;
