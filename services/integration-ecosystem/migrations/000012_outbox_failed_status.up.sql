-- The outbox relay could never park a failed event.
--
-- 000002 created integration.outbox with CHECK (status IN ('PENDING','PROCESSED')).
-- The relay's failure path sets status = 'FAILED', so every publish failure hit a
-- check-constraint violation, the UPDATE was rejected, and the row stayed PENDING.
-- The next 5-second poll picked it up again — an unbounded retry loop that also
-- filled the log with two errors per event per poll.
--
-- Observed in production as connector.registered event
-- 92d191a7-bb89-4f46-9cda-684cc96050d3 retrying every 5s indefinitely.
--
-- integration-ecosystem was the only one of the fourteen services with an outbox
-- to omit 'FAILED'; the other thirteen all allow it. This aligns it with them.

ALTER TABLE integration.outbox
    DROP CONSTRAINT IF EXISTS outbox_status_check;

ALTER TABLE integration.outbox
    ADD CONSTRAINT outbox_status_check
    CHECK (status IN ('PENDING', 'PROCESSED', 'FAILED'));

-- Without these the relay had nowhere to put the reason it was handed. A parked
-- event with no recorded cause has to be diagnosed from logs that have usually
-- rotated by the time anyone looks.
ALTER TABLE integration.outbox
    ADD COLUMN IF NOT EXISTS retry_count INT NOT NULL DEFAULT 0;

ALTER TABLE integration.outbox
    ADD COLUMN IF NOT EXISTS last_error TEXT;

ALTER TABLE integration.outbox
    ADD COLUMN IF NOT EXISTS failed_at TIMESTAMPTZ;

-- The pending index carried no status predicate, so it also indexed rows the
-- relay will never poll again. Narrowed to the rows it actually scans.
DROP INDEX IF EXISTS integration.idx_integration_outbox_status;

CREATE INDEX IF NOT EXISTS idx_integration_outbox_pending
    ON integration.outbox (created_at ASC)
    WHERE status = 'PENDING';

CREATE INDEX IF NOT EXISTS idx_integration_outbox_failed
    ON integration.outbox (failed_at DESC)
    WHERE status = 'FAILED';
