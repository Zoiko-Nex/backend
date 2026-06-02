CREATE SCHEMA IF NOT EXISTS tenancy;

CREATE TABLE IF NOT EXISTS tenancy.tenants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(255) NOT NULL,
    domain_suffix VARCHAR(255) NOT NULL,
    status VARCHAR(50) NOT NULL DEFAULT 'Provisioned',
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_tenant_status CHECK (status IN ('Provisioned', 'Active', 'Suspended', 'Archived'))
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_tenants_domain_lower ON tenancy.tenants (LOWER(domain_suffix));

CREATE TABLE IF NOT EXISTS tenancy.brands (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenancy.tenants(id) ON DELETE CASCADE,
    name VARCHAR(255) NOT NULL,
    code_name VARCHAR(100) NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_brand_code CHECK (code_name ~ '^[a-z0-9-]+$')
);

CREATE INDEX IF NOT EXISTS idx_brands_tenant ON tenancy.brands(tenant_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_brands_tenant_code ON tenancy.brands(tenant_id, LOWER(code_name));
