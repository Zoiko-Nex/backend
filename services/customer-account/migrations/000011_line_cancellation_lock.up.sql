-- Line cancellations and the Safe Connections account lock (47 CFR 64.6402(k)).
-- A cancellation check is recorded beside port-outs and SIM changes, and a
-- cancellation can be marked as part of a separation like the other changes.
ALTER TABLE customer.protection_requests
    DROP CONSTRAINT IF EXISTS chk_protection_request_type;
ALTER TABLE customer.protection_requests
    ADD CONSTRAINT chk_protection_request_type CHECK (request_type IN ('PORT_OUT','SIM_CHANGE','LINE_CANCELLATION'));

ALTER TABLE customer.safe_connections_case_lines
    ADD COLUMN IF NOT EXISTS cancellation_requested BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE customer.safe_connections_case_lines
    DROP CONSTRAINT IF EXISTS chk_sc_line_changes;
ALTER TABLE customer.safe_connections_case_lines
    ADD CONSTRAINT chk_sc_line_changes
    CHECK (role <> 'ABUSER' OR NOT (sim_change_requested OR port_out_requested OR cancellation_requested));
