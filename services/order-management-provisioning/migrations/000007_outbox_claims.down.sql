-- Migration: 000007_outbox_claims.down.sql
-- Reverses 000007_outbox_claims.up.sql.
--
-- A row claimed but not yet published goes back to PENDING so the previous
-- relay publishes it; nothing is dropped.

DROP INDEX IF EXISTS ordering.idx_outbox_claimable;

UPDATE ordering.outbox SET status = 'PENDING' WHERE status = 'PUBLISHING';

ALTER TABLE ordering.outbox DROP CONSTRAINT IF EXISTS chk_outbox_status;
ALTER TABLE ordering.outbox
    ADD CONSTRAINT chk_outbox_status
    CHECK (status IN ('PENDING','PROCESSED','FAILED'));

ALTER TABLE ordering.outbox
    DROP COLUMN IF EXISTS available_at,
    DROP COLUMN IF EXISTS claimed_at;
