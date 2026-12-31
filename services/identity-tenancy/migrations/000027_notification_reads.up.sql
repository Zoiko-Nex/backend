-- Staff notifications (closure item 42). Class C: which open tasks a person has
-- already seen. The tasks stay in their own domains; only a key is kept here,
-- such as ticket:<id>:late, and never what the task says. brand_id stays empty:
-- a person's marks cover every brand of the tenant.
CREATE TABLE identity.notification_reads (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    brand_id UUID,
    country_code VARCHAR(10),
    jurisdiction_code VARCHAR(50),
    data_residency_region VARCHAR(50),
    user_id UUID NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    item_key VARCHAR(140) NOT NULL,
    read_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    status VARCHAR(20) NOT NULL DEFAULT 'Read',
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by VARCHAR(255) NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by VARCHAR(255) NOT NULL,
    deleted_at TIMESTAMPTZ,
    deleted_by VARCHAR(255),
    correlation_id VARCHAR(255),
    causation_id VARCHAR(255),
    source_system VARCHAR(100) NOT NULL DEFAULT 'identity-tenancy',
    trace_id VARCHAR(255),
    evidence_id VARCHAR(255),
    CONSTRAINT uq_notification_read UNIQUE (user_id, item_key)
);

ALTER TABLE identity.notification_reads ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON identity.notification_reads
    USING (tenant_id = current_setting('app.current_tenant_id', true)::uuid);
