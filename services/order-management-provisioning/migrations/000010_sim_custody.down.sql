DROP TABLE IF EXISTS ordering.sim_custody_events;
ALTER TABLE ordering.sim_records DROP CONSTRAINT IF EXISTS chk_sim_custody_state;
ALTER TABLE ordering.sim_records
    DROP COLUMN IF EXISTS custody_changed_by,
    DROP COLUMN IF EXISTS custody_changed_at,
    DROP COLUMN IF EXISTS custody_location,
    DROP COLUMN IF EXISTS custody_state;
