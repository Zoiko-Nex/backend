-- Transactional outbox — ZN-ADR-010 (platform-wide mandate)
-- Every mutation writes an event here in the same DB transaction.
-- The outbox relay goroutine polls this table and publishes to Kafka.

CREATE TABLE IF NOT EXISTS reporting.outbox (
    id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type VARCHAR(100) NOT NULL,
    aggregate_id   UUID         NOT NULL,
    event_type     VARCHAR(255) NOT NULL,  -- format: reporting.entity.action.v1
    payload_json   JSONB        NOT NULL,  -- full ADR-010 event envelope
    status         VARCHAR(20)  NOT NULL DEFAULT 'PENDING'
                       CHECK (status IN ('PENDING', 'PROCESSED', 'FAILED')),
    retry_count    INT          NOT NULL DEFAULT 0 CONSTRAINT chk_retry_count CHECK (retry_count >= 0),
    last_error     TEXT,
    schema_version VARCHAR(20)  NOT NULL DEFAULT 'v1',
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    processed_at   TIMESTAMPTZ
);

COMMENT ON TABLE reporting.outbox IS
    'owner:reporting-regulatory | class:C | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_reporting_outbox_pending ON reporting.outbox (created_at ASC)
    WHERE status = 'PENDING';
