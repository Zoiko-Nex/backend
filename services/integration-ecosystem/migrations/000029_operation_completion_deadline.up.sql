-- Integration Ecosystem — completion deadline per operation (#79, ZN-INT-IDD-001 §11)
--
-- A provider that completes writes asynchronously (Nexus answers "100
-- INPROGRESS" and reports the outcome later by callback) leaves the invocation
-- PENDING until that callback arrives. Reconciliation reported TIMEOUT and
-- OUTCOME_UNKNOWN but never a PENDING write, so an activation whose callback
-- never came — or was refused at the allowlist — stayed PENDING with nobody told.
--
-- How long is too long differs by operation (an activation completes in seconds,
-- a port in days) and by provider, and is the provider's to state, not ours to
-- guess. So it is data, set per operation by an operator from the provider's
-- answer. NULL means "not stated": nothing is reported for that operation, and
-- the certification readiness report lists it as a G6 gap instead.

ALTER TABLE integration.connector_operations
    ADD COLUMN IF NOT EXISTS completion_deadline_seconds INT
        CHECK (completion_deadline_seconds IS NULL OR completion_deadline_seconds > 0);

COMMENT ON COLUMN integration.connector_operations.completion_deadline_seconds IS
    'Seconds within which a PENDING invocation of this operation must be completed by a final callback before reconciliation reports it (P1). NULL = not stated by the provider; nothing reported.';

-- The reconciliation query reads PENDING rows not yet completed. Rows that
-- completed or never pended are the overwhelming majority, so index only these.
CREATE INDEX IF NOT EXISTS idx_connector_invocations_open_pending
    ON integration.connector_invocations (tenant_id, connector_id, operation_name, created_at)
    WHERE outcome = 'PENDING' AND completion_final = FALSE;
