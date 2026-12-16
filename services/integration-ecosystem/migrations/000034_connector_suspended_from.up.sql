-- Integration Ecosystem: remember the state a connector was suspended from (#163)
--
-- Suspension is now allowed from SANDBOX and CERTIFIED as well as ACTIVE, and
-- resuming must return to that same state. Existing suspended rows could only
-- have come from ACTIVE; the code reads NULL as ACTIVE, so nothing is backfilled.
ALTER TABLE integration.connectors
    ADD COLUMN IF NOT EXISTS suspended_from TEXT
    CONSTRAINT ck_connector_suspended_from CHECK (suspended_from IN ('SANDBOX', 'CERTIFIED', 'ACTIVE'));
