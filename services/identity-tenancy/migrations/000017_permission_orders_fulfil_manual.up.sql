-- Issue #68: register the orders:fulfil_manual permission in the catalog.
--
-- order-management-provisioning's manual fulfilment queue (/v1/manual-tasks)
-- requires this exact action in the caller's token. identity-tenancy places
-- every action a user is allowed by their roles/access policies into the JWT
-- "roles" claim (deriveRoles), so granting it is an ordinary policy rule:
--
--   {"effect":"allow","action_pattern":"orders:fulfil_manual","resource_pattern":"*"}
--
-- set on a role or group for named internal Zoiko operations staff
-- (PUT /v1/roles/{id}/permissions or /v1/groups/{id}/permissions). A wildcard
-- ("*") policy does NOT confer it: wildcard holders are issued
-- role_tenant_admin/role_platform_admin instead, which the queue deliberately
-- does not accept as a substitute.
--
-- The catalog row only makes the permission visible in GET /v1/permissions and
-- the role-permission picker; grants live in access policies and are not
-- affected by this row. The fixed id keeps the insert idempotent and lets the
-- down migration remove exactly this row.
INSERT INTO "authorization".permissions (id, name, action, resource_pattern, group_label, description)
SELECT 'e6800000-0000-4068-8068-000000000068', 'Fulfil Manual Orders', 'orders:fulfil_manual', '*', 'orders',
       'Claim, complete and fail manual fulfilment tasks (internal staff only)'
WHERE NOT EXISTS (
    SELECT 1 FROM "authorization".permissions WHERE LOWER(action) = 'orders:fulfil_manual'
);
