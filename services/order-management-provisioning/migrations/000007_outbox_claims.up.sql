-- Migration: 000007_outbox_claims.up.sql
-- Service: order-management-provisioning
-- Outbox claiming, retry and restart safety.
--
-- Until now the relay selected PENDING rows with FOR UPDATE SKIP LOCKED on a
-- bare pool query. The lock ended with that statement, so two relays (two
-- replicas) could read and publish the same rows, and a single Kafka failure
-- parked a row as FAILED for good.
--
-- A relay now claims rows: inside one transaction it locks a batch with
-- FOR UPDATE SKIP LOCKED and marks it PUBLISHING with claimed_at, so another
-- relay neither waits for nor reads those rows. A row is PROCESSED after a
-- successful publish. A failed publish returns it to PENDING with retry_count,
-- last_error and a backoff (available_at), and parks it as FAILED only after the
-- relay's attempt limit. A claim older than the relay's lease (a process stopped
-- mid-batch) is claimed again: delivery is at least once, and consumers
-- deduplicate on the envelope's event_id, which never changes.
--
-- Additive: the status set is widened and two nullable columns are added. No
-- existing row is rewritten.

ALTER TABLE ordering.outbox DROP CONSTRAINT IF EXISTS chk_outbox_status;
ALTER TABLE ordering.outbox
    ADD CONSTRAINT chk_outbox_status
    CHECK (status IN ('PENDING','PUBLISHING','PROCESSED','FAILED'));

ALTER TABLE ordering.outbox
    ADD COLUMN IF NOT EXISTS claimed_at   TIMESTAMP WITH TIME ZONE,
    ADD COLUMN IF NOT EXISTS available_at TIMESTAMP WITH TIME ZONE;

COMMENT ON COLUMN ordering.outbox.claimed_at IS
    'When a relay claimed the row for publishing (status PUBLISHING). A claim older than the relay lease is claimed again.';
COMMENT ON COLUMN ordering.outbox.available_at IS
    'Earliest time a PENDING row may be claimed after a failed publish. NULL means now.';

-- Rows a relay can claim: PENDING, or PUBLISHING with an expired claim.
CREATE INDEX IF NOT EXISTS idx_outbox_claimable
    ON ordering.outbox (created_at)
    WHERE status IN ('PENDING','PUBLISHING');
