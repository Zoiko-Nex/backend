-- Adds display metadata to authorization.permissions so it can finally serve
-- as a real, human-readable permission catalog (GET /v1/permissions) instead
-- of being a write-only, unused table. group_label is the action's domain
-- segment (e.g. "tenant" for "tenant:policy:write") used to group the catalog
-- into sections in the role-permission picker UI; description is the
-- human-readable label shown next to each checkbox.

ALTER TABLE "authorization".permissions ADD COLUMN IF NOT EXISTS group_label VARCHAR(100) NOT NULL DEFAULT '';
ALTER TABLE "authorization".permissions ADD COLUMN IF NOT EXISTS description VARCHAR(255) NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_permissions_group_label ON "authorization".permissions (group_label);
