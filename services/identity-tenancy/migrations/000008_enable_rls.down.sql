ALTER TABLE tenancy.tenants DISABLE ROW LEVEL SECURITY;
ALTER TABLE identity.users DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON tenancy.tenants;
DROP POLICY IF EXISTS tenant_isolation ON identity.users;
