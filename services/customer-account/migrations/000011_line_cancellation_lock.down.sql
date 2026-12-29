ALTER TABLE customer.safe_connections_case_lines
    DROP CONSTRAINT IF EXISTS chk_sc_line_changes;
ALTER TABLE customer.safe_connections_case_lines
    DROP COLUMN IF EXISTS cancellation_requested;
ALTER TABLE customer.safe_connections_case_lines
    ADD CONSTRAINT chk_sc_line_changes CHECK (role <> 'ABUSER' OR NOT (sim_change_requested OR port_out_requested));

-- NOT VALID: cancellation checks already recorded are evidence and are kept;
-- the constraint applies to new rows.
ALTER TABLE customer.protection_requests
    DROP CONSTRAINT IF EXISTS chk_protection_request_type;
ALTER TABLE customer.protection_requests
    ADD CONSTRAINT chk_protection_request_type CHECK (request_type IN ('PORT_OUT','SIM_CHANGE')) NOT VALID;
