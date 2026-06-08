CREATE SCHEMA IF NOT EXISTS "authorization";

CREATE TABLE IF NOT EXISTS "authorization".roles (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    name VARCHAR(100) NOT NULL,
    description VARCHAR(255) NOT NULL,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_roles_tenant_name ON "authorization".roles (tenant_id, LOWER(name));

CREATE TABLE IF NOT EXISTS "authorization".permissions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name VARCHAR(100) NOT NULL,
    action VARCHAR(100) NOT NULL,
    resource_pattern VARCHAR(255) NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_permissions_action ON "authorization".permissions (LOWER(action));

CREATE TABLE IF NOT EXISTS "authorization".access_policies (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    name VARCHAR(150) NOT NULL,
    subject_type VARCHAR(50) NOT NULL,
    subject_id UUID NOT NULL,
    rules_json JSONB NOT NULL, -- Holds array of policy rule structures
    signature VARCHAR(255) NOT NULL, -- Cryptographic HMAC-SHA256 signature
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_policy_subj CHECK (subject_type IN ('User', 'ServiceAccount', 'Group'))
);

CREATE INDEX IF NOT EXISTS idx_policies_subject ON "authorization".access_policies (tenant_id, subject_type, subject_id);
CREATE INDEX IF NOT EXISTS idx_policies_rules_json ON "authorization".access_policies USING GIN (rules_json);

CREATE TABLE IF NOT EXISTS "authorization".groups (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    name VARCHAR(100) NOT NULL,
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_groups_tenant_name ON "authorization".groups (tenant_id, LOWER(name));

CREATE TABLE IF NOT EXISTS "authorization".group_members (
    group_id UUID NOT NULL REFERENCES "authorization".groups(id) ON DELETE CASCADE,
    user_id UUID NOT NULL, -- Logical reference to user
    joined_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (group_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_group_members_user ON "authorization".group_members (user_id);
