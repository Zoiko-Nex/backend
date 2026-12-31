-- A new number for a line in service (closure item 15). The carrier picks the
-- number from the area asked for; new_msisdn is what its record of the line shows.
ALTER TABLE ordering.line_actions
    ADD COLUMN IF NOT EXISTS postal_code VARCHAR(5) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS new_msisdn  TEXT       NOT NULL DEFAULT '';
ALTER TABLE ordering.line_actions DROP CONSTRAINT IF EXISTS line_actions_kind_check;
ALTER TABLE ordering.line_actions ADD CONSTRAINT line_actions_kind_check
    CHECK (kind IN ('SUSPEND','RESUME','CHANGE_SIM','CHANGE_PLAN','CHANGE_NUMBER','TURN_OFF'));
ALTER TABLE ordering.line_actions ADD CONSTRAINT chk_line_action_number
    CHECK ((kind = 'CHANGE_NUMBER') = (postal_code <> '')
       AND (new_msisdn = '' OR kind = 'CHANGE_NUMBER')
       AND (kind <> 'CHANGE_NUMBER' OR status <> 'DONE' OR new_msisdn <> ''));
