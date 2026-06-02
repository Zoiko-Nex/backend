CREATE SCHEMA IF NOT EXISTS identity;

CREATE TABLE IF NOT EXISTS identity.users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    brand_id UUID NOT NULL,
    email VARCHAR(255) NOT NULL,
    full_name VARCHAR(255) NOT NULL,
    status VARCHAR(50) NOT NULL DEFAULT 'Registered',
    credential_id UUID NOT NULL, -- Logical link to credential schema
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_user_status CHECK (status IN ('Registered', 'Active', 'Suspended', 'Terminated'))
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_tenant_email ON identity.users (tenant_id, LOWER(email));
CREATE INDEX IF NOT EXISTS idx_users_tenant_status ON identity.users (tenant_id, status);

CREATE TABLE IF NOT EXISTS identity.service_accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    brand_id UUID NOT NULL,
    technical_name VARCHAR(100) NOT NULL,
    description VARCHAR(255) NOT NULL,
    status VARCHAR(50) NOT NULL DEFAULT 'Active',
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_sa_status CHECK (status IN ('Active', 'Suspended', 'Terminated')),
    CONSTRAINT chk_sa_name CHECK (technical_name ~ '^[a-z0-9-_]+$')
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_sa_tenant_name ON identity.service_accounts (tenant_id, LOWER(technical_name));

CREATE TABLE IF NOT EXISTS identity.api_keys (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    service_account_id UUID NOT NULL REFERENCES identity.service_accounts(id) ON DELETE CASCADE,
    token_prefix VARCHAR(8) NOT NULL,
    token_hash VARCHAR(64) NOT NULL, -- SHA-256 Hash
    expires_at TIMESTAMP WITH TIME ZONE NOT NULL,
    status VARCHAR(50) NOT NULL DEFAULT 'Active',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_apikey_status CHECK (status IN ('Active', 'Revoked', 'Expired'))
);

CREATE INDEX IF NOT EXISTS idx_api_keys_prefix ON identity.api_keys (token_prefix);
CREATE UNIQUE INDEX IF NOT EXISTS idx_api_keys_hash ON identity.api_keys (token_hash);

CREATE TABLE IF NOT EXISTS identity.client_credentials (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    service_account_id UUID NOT NULL REFERENCES identity.service_accounts(id) ON DELETE CASCADE,
    client_id VARCHAR(100) NOT NULL,
    client_secret_hash VARCHAR(255) NOT NULL,
    redirect_uris TEXT[] NOT NULL,
    allowed_scopes TEXT[] NOT NULL,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_clients_id ON identity.client_credentials (client_id);
