-- Safe Connections account lock (47 CFR 64.6402(k), (l)). While a complete
-- line separation request is open, SIM changes and port-outs on the affected
-- account are refused, except those the request itself needs. The lock is read
-- from the open case, so it ends when the case is closed. These columns say
-- which change a named line needs as part of its separation.
ALTER TABLE customer.safe_connections_case_lines
    ADD COLUMN IF NOT EXISTS sim_change_requested BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS port_out_requested   BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE customer.safe_connections_case_lines
    ADD CONSTRAINT chk_sc_line_changes CHECK (role <> 'ABUSER' OR NOT (sim_change_requested OR port_out_requested));

-- Read on every port-out validation and SIM-change check.
CREATE INDEX IF NOT EXISTS idx_sc_case_lines_msisdn
    ON customer.safe_connections_case_lines (tenant_id, msisdn);
