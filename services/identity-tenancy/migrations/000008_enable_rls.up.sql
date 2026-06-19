ALTER TABLE tenancy.tenants ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity.users ENABLE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON tenancy.tenants
    USING (id = current_setting('app.current_tenant_id', true)::uuid);

CREATE POLICY tenant_isolation ON identity.users
    USING (tenant_id = current_setting('app.current_tenant_id', true)::uuid);
