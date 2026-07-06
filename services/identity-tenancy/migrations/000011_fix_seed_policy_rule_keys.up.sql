-- seed/seed.sql originally wrote the Acme admin's wildcard access policy
-- with rule keys "action"/"resource" instead of "action_pattern"/
-- "resource_pattern" — the JSON keys internal/domain/authorization
-- .PolicyRule actually decodes (`json:"action_pattern"` /
-- `json:"resource_pattern"`). Every read of this row has therefore
-- unmarshalled ActionPattern/ResourcePattern as empty strings, so
-- HasWildcardAccess has never recognized this policy as a wildcard grant —
-- masked until now by a separate bug in deriveRoles that defaulted every
-- non-wildcard user to role_tenant_admin regardless. Correct the known
-- seeded row in place; scoped by exact old value so it only touches that
-- row and is a no-op if seed.sql has already been fixed/rerun.
UPDATE "authorization".access_policies
SET rules_json = '[{"effect":"allow","action_pattern":"*","resource_pattern":"*"}]'::jsonb
WHERE id = 'a1111111-1111-4111-8111-111111111111'
  AND rules_json = '[{"effect":"allow","action":"*","resource":"*"}]'::jsonb;
