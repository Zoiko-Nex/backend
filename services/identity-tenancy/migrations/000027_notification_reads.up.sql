-- Staff notifications (closure item 42). Class C: which open tasks a person has
-- already seen. The tasks stay in their own domains; only a key is kept here,
-- such as ticket:<id>:late, and never what the task says.
CREATE TABLE identity.notification_reads (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    user_id UUID NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    item_key VARCHAR(140) NOT NULL,
    read_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    source_system VARCHAR(100) NOT NULL DEFAULT 'identity-tenancy',
    PRIMARY KEY (user_id, item_key)
);

ALTER TABLE identity.notification_reads ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON identity.notification_reads
    USING (tenant_id = current_setting('app.current_tenant_id', true)::uuid);
