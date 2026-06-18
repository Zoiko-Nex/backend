-- Transactional outbox — ZN-ADR-010
-- Every mutation writes an event here in the same DB transaction.
-- The outbox relay goroutine polls this table and publishes to Kafka.

CREATE TABLE IF NOT EXISTS reporting.outbox (
    id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type VARCHAR(100) NOT NULL,
    aggregate_id   UUID         NOT NULL,
    event_type     VARCHAR(200) NOT NULL,
    payload        JSONB        NOT NULL,
    status         VARCHAR(20)  NOT NULL DEFAULT 'PENDING'
                       CHECK (status IN ('PENDING', 'PROCESSED', 'FAILED')),
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE reporting.outbox IS
    'owner:reporting-regulatory | class:C | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_reporting_outbox_pending ON reporting.outbox (status, created_at)
    WHERE status = 'PENDING';
