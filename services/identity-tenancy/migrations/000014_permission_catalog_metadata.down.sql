DROP INDEX IF EXISTS "authorization".idx_permissions_group_label;

ALTER TABLE "authorization".permissions DROP COLUMN IF EXISTS description;
ALTER TABLE "authorization".permissions DROP COLUMN IF EXISTS group_label;
