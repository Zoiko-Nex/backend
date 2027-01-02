DROP INDEX IF EXISTS ordering.idx_sim_usage_due;
ALTER TABLE ordering.sim_records DROP COLUMN IF EXISTS usage_read_on;
