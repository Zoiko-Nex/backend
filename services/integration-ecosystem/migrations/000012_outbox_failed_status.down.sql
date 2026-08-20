-- Reverting re-breaks the relay's failure path; only useful to undo a bad deploy.
-- Rows already parked as FAILED must be moved off that value first, or the
-- narrower constraint cannot be applied.

DROP INDEX IF EXISTS integration.idx_integration_outbox_failed;
DROP INDEX IF EXISTS integration.idx_integration_outbox_pending;

UPDATE integration.outbox SET status = 'PENDING' WHERE status = 'FAILED';

ALTER TABLE integration.outbox DROP CONSTRAINT IF EXISTS outbox_status_check;
ALTER TABLE integration.outbox
    ADD CONSTRAINT outbox_status_check
    CHECK (status IN ('PENDING', 'PROCESSED'));

ALTER TABLE integration.outbox DROP COLUMN IF EXISTS failed_at;
ALTER TABLE integration.outbox DROP COLUMN IF EXISTS last_error;
ALTER TABLE integration.outbox DROP COLUMN IF EXISTS retry_count;

CREATE INDEX IF NOT EXISTS idx_integration_outbox_status
    ON integration.outbox (status, created_at ASC);
