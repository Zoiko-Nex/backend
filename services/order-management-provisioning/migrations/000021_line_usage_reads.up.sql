-- The day each line's usage was last asked for at the carrier (issue #114), so
-- that each line is read once a day whatever number of instances run.
ALTER TABLE ordering.sim_records ADD COLUMN IF NOT EXISTS usage_read_on DATE;
CREATE INDEX IF NOT EXISTS idx_sim_usage_due ON ordering.sim_records (tenant_id, brand_id, usage_read_on)
    WHERE status = 'ACTIVATED' AND deleted_at IS NULL;
