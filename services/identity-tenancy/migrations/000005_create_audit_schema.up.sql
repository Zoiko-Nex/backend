CREATE SCHEMA IF NOT EXISTS audit;

CREATE TABLE IF NOT EXISTS audit.outbox (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(), -- High-speed sequential UUID in production
    aggregate_type VARCHAR(100) NOT NULL,
    aggregate_id UUID NOT NULL,
    event_type VARCHAR(150) NOT NULL,
    payload_json JSONB NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    status VARCHAR(50) NOT NULL DEFAULT 'PENDING'
);

CREATE INDEX IF NOT EXISTS idx_outbox_status_created ON audit.outbox (status, created_at ASC);

-- Declarative Range Partitioning by Timestamp
CREATE TABLE IF NOT EXISTS audit.audit_trails (
    id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    event_type VARCHAR(100) NOT NULL,
    actor_id UUID NOT NULL,
    actor_type VARCHAR(50) NOT NULL,
    client_ip VARCHAR(45) NOT NULL,
    user_agent VARCHAR(255) NOT NULL,
    payload_json JSONB NOT NULL,
    row_signature VARCHAR(255) NOT NULL,
    timestamp TIMESTAMP WITH TIME ZONE NOT NULL,
    PRIMARY KEY (id, timestamp)
) PARTITION BY RANGE (timestamp);

-- Provision Initial Monthly Partitions
CREATE TABLE IF NOT EXISTS audit.audit_trails_2026_06 PARTITION OF audit.audit_trails
    FOR VALUES FROM ('2026-06-01 00:00:00+00') TO ('2026-07-01 00:00:00+00');

CREATE TABLE IF NOT EXISTS audit.audit_trails_2026_07 PARTITION OF audit.audit_trails
    FOR VALUES FROM ('2026-07-01 00:00:00+00') TO ('2026-08-01 00:00:00+00');

-- Partition-local Indexes
CREATE INDEX IF NOT EXISTS idx_audit_tenant_time_2026_06 ON audit.audit_trails_2026_06 (tenant_id, timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_audit_tenant_time_2026_07 ON audit.audit_trails_2026_07 (tenant_id, timestamp DESC);
