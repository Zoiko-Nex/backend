-- Route → Role bindings. A super-admin assigns a role to a URL; the URL is
-- reduced to a canonical_key (host|resource|action) so that structurally
-- different but semantically identical URLs collide on the unique index below
-- rather than creating duplicate bindings.

CREATE TABLE IF NOT EXISTS "authorization".route_role_bindings (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     UUID NOT NULL,
    role_id       UUID NOT NULL REFERENCES "authorization".roles(id) ON DELETE CASCADE,
    role_name     VARCHAR(100) NOT NULL,          -- denormalized for display
    raw_url       VARCHAR(2048) NOT NULL,          -- exactly what the admin typed
    canonical_key VARCHAR(1024) NOT NULL,          -- host|resource|action
    host          VARCHAR(255) NOT NULL DEFAULT '',
    resource_path VARCHAR(512) NOT NULL DEFAULT '',
    action        VARCHAR(50)  NOT NULL DEFAULT 'view',
    created_by    UUID,
    created_at    TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- The dedup guarantee: one binding per canonical route per tenant. Two URLs
-- that fold to the same canonical_key cannot both be inserted; the usecase
-- checks first and returns the existing row, and this index is the backstop
-- against a race.
CREATE UNIQUE INDEX IF NOT EXISTS idx_route_bindings_tenant_key
    ON "authorization".route_role_bindings (tenant_id, canonical_key);

CREATE INDEX IF NOT EXISTS idx_route_bindings_role
    ON "authorization".route_role_bindings (role_id);
