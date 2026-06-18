-- Integration Ecosystem — Transactional Outbox
-- ZN-ADR-010: guaranteed at-least-once event delivery via outbox pattern

CREATE TABLE IF NOT EXISTS integration.outbox (
    id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type VARCHAR(100) NOT NULL,
    aggregate_id   UUID         NOT NULL,
    event_type     VARCHAR(150) NOT NULL,
    payload_json   JSONB        NOT NULL,
    status         VARCHAR(50)  NOT NULL DEFAULT 'PENDING'
                       CHECK (status IN ('PENDING','PROCESSED')),
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE integration.outbox IS
    'owner:integration-ecosystem | class:B | data_residency:required';

CREATE INDEX IF NOT EXISTS idx_integration_outbox_status ON integration.outbox (status, created_at ASC);
