DROP INDEX IF EXISTS customer.idx_sc_case_lines_msisdn;
ALTER TABLE customer.safe_connections_case_lines
    DROP CONSTRAINT IF EXISTS chk_sc_line_changes,
    DROP COLUMN IF EXISTS port_out_requested,
    DROP COLUMN IF EXISTS sim_change_requested;
