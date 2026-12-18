-- ─────────────────────────────────────────────────────────────────────────────
-- identity-tenancy — Production-shaped seed data
--
-- Populates ONE fully-formed tenant ("Acme Telecom") with a brand, two human
-- users (one normal, one MFA-gated), a real bcrypt credential, an RBAC role +
-- permission + access policy, a group with a member, a service account, and a
-- machine-to-machine OAuth client. Every row uses a FIXED UUID so the frontend
-- and tests can reference them deterministically (see SEED.md).
--
-- Idempotent: safe to run multiple times. Re-running will not duplicate rows.
--
-- Apply with:
--   psql "$POSTGRES_DSN" -f seed/seed.sql
-- or (no psql installed) via the wrapper:
--   bash seed/seed.sh
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── 1. Tenant ────────────────────────────────────────────────────────────────
INSERT INTO tenancy.tenants (id, name, domain_suffix, status, version)
VALUES ('1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', 'Acme Telecom Corporation', 'acme.zoikonex.com', 'Active', 1)
ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status, name = EXCLUDED.name;

-- ── 2. Brand ─────────────────────────────────────────────────────────────────
INSERT INTO tenancy.brands (id, tenant_id, name, code_name)
VALUES ('b1a2b3c4-d5e6-47a8-89c0-d1e2f3a4b5c6', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', 'Acme Mobile', 'acme-mobile')
ON CONFLICT (id) DO NOTHING;

-- ── 2a. MVNO tenants (development only) ──────────────────────────────────────
-- Zoiko Mobile USA and DriverX Mobile hold separate T-Mobile partner accounts,
-- so each is its own tenant; integration-ecosystem seeds one Nexus connector in
-- each. Neither is the Acme tenant, and neither shares a brand with another.
INSERT INTO tenancy.tenants (id, name, domain_suffix, status, version)
VALUES ('a1000000-0000-4000-8000-000000000001', 'Zoiko Mobile USA (dev)', 'zoiko-mobile-usa.dev.zoikonex.com', 'Active', 1),
       ('a1000000-0000-4000-8000-000000000002', 'DriverX Mobile (dev)', 'driverx-mobile.dev.zoikonex.com', 'Active', 1)
ON CONFLICT (id) DO NOTHING;

INSERT INTO tenancy.brands (id, tenant_id, name, code_name)
VALUES ('b2000000-0000-4000-8000-000000000001', 'a1000000-0000-4000-8000-000000000001', 'Zoiko Mobile USA', 'zoiko-mobile-usa'),
       ('b2000000-0000-4000-8000-000000000002', 'a1000000-0000-4000-8000-000000000002', 'DriverX Mobile', 'driverx-mobile')
ON CONFLICT (id) DO NOTHING;

-- ── 3. Users ─────────────────────────────────────────────────────────────────
-- 3a. Primary login user — logs in directly (NO MFA). Use this for happy-path login.
INSERT INTO identity.users (id, tenant_id, brand_id, email, full_name, status, version)
VALUES (
  '11111111-1111-4111-8111-111111111111',
  '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
  'b1a2b3c4-d5e6-47a8-89c0-d1e2f3a4b5c6',
  'admin@acme.com', 'Acme Admin', 'Active', 1)
ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status;

-- 3b. MFA-gated user — the handler forces an MFA challenge for engineer@acme.com.
--     Use this to exercise the /v1/sessions/mfa step-up flow.
INSERT INTO identity.users (id, tenant_id, brand_id, email, full_name, status, version)
VALUES (
  '9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d',
  '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
  'b1a2b3c4-d5e6-47a8-89c0-d1e2f3a4b5c6',
  'engineer@acme.com', 'Jane Doe', 'Active', 1)
ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status;

-- ── 4. Credentials (bcrypt of "SecurePassword123") ───────────────────────────
-- One authenticator per user, linked by identity_id. The login handler resolves
-- the credential by user-id and bcrypt-compares the supplied password.
INSERT INTO credential.authenticators (id, identity_id, password_hash, failure_count)
VALUES (
  'c1111111-1111-4111-8111-111111111111',
  '11111111-1111-4111-8111-111111111111',
  '$2a$10$2SlefFgdEl8AYj/C5g10YuPeJ.n/8CX5xoINaEaewVcdvOXkSUUUW', 0)
ON CONFLICT (id) DO NOTHING;

INSERT INTO credential.authenticators (id, identity_id, password_hash, failure_count)
VALUES (
  'c2222222-2222-4222-8222-222222222222',
  '9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d',
  '$2a$10$2SlefFgdEl8AYj/C5g10YuPeJ.n/8CX5xoINaEaewVcdvOXkSUUUW', 0)
ON CONFLICT (id) DO NOTHING;

-- Link each user back to its credential.
UPDATE identity.users SET credential_id = 'c1111111-1111-4111-8111-111111111111'
  WHERE id = '11111111-1111-4111-8111-111111111111' AND credential_id IS NULL;
UPDATE identity.users SET credential_id = 'c2222222-2222-4222-8222-222222222222'
  WHERE id = '9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d' AND credential_id IS NULL;

-- ── 5. RBAC: Role + Permission + Access Policy ───────────────────────────────
INSERT INTO "authorization".roles (id, tenant_id, name, description, version)
VALUES (
  'd1111111-1111-4111-8111-111111111111',
  '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
  'tenant_admin', 'Full administrative access within the tenant', 1)
ON CONFLICT (id) DO NOTHING;

-- Full permission catalog: every action actually enforced by this service's
-- RequireScope checks (see internal/delivery/http/server.go route table),
-- with group_label/description added by migration 000014 so GET /v1/permissions
-- can render a real, grouped, human-readable picker instead of raw wildcard strings.
INSERT INTO "authorization".permissions (id, name, action, resource_pattern, group_label, description)
VALUES
  ('e1111111-1111-4111-8111-111111111111', 'Manage Tenants', 'platform:admin:write', '*', 'platform', 'Create/update tenants, provision tenant admins'),
  ('e2222222-2222-4222-8222-222222222222', 'View Tenants', 'platform:admin:read', '*', 'platform', 'List all tenants'),
  ('e3333333-3333-4333-8333-333333333333', 'Create Users', 'tenant:user:create', '*', 'tenant', 'Create/invite users'),
  ('e4444444-4444-4444-8444-444444444444', 'View Users', 'tenant:user:read', '*', 'tenant', 'List users'),
  ('e5555555-5555-4555-8555-555555555555', 'View Sessions', 'user:session:read', '*', 'user', 'List sessions'),
  ('e6666666-6666-4666-8666-666666666666', 'Manage Roles', 'tenant:auth:write', '*', 'tenant', 'Create roles, manage role membership'),
  ('e7777777-7777-4777-8777-777777777777', 'View Roles', 'tenant:auth:read', '*', 'tenant', 'List roles, view role permissions/members'),
  ('e8888888-8888-4888-8888-888888888888', 'Manage Permissions', 'tenant:policy:write', '*', 'tenant', 'Set role/group permissions, create policies'),
  ('e9999999-9999-4999-8999-999999999999', 'Manage Groups', 'tenant:group:write', '*', 'tenant', 'Create groups, manage group membership'),
  ('e0000000-0000-4000-8000-000000000000', 'View Groups', 'tenant:group:read', '*', 'tenant', 'List groups, view group permissions/members'),
  ('eaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', 'View Audit Trail', 'tenant:audit:read', '*', 'tenant', 'Read audit trail'),
  ('ebbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb', 'Manage Brands', 'tenant:brand:write', '*', 'tenant', 'Add brands to this tenant'),
  ('eccccccc-cccc-4ccc-8ccc-cccccccccccc', 'View Brands', 'tenant:brand:read', '*', 'tenant', 'List this tenant''s brands')
ON CONFLICT (id) DO NOTHING;

INSERT INTO "authorization".access_policies (id, tenant_id, name, subject_type, subject_id, rules_json, signature, version)
VALUES (
  'a1111111-1111-4111-8111-111111111111',
  '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
  'Admin-Full-Access', 'User', '11111111-1111-4111-8111-111111111111',
  '[{"effect":"allow","action_pattern":"*","resource_pattern":"*"}]'::jsonb,
  'seed_hmac_signature_placeholder', 1)
ON CONFLICT (id) DO NOTHING;

-- ── 6. Group + member ────────────────────────────────────────────────────────
-- The POST /v1/groups/{id}/members endpoint adds members to an EXISTING group.
-- This is that group. Add the admin user as an initial member.
INSERT INTO "authorization".groups (id, tenant_id, name, version)
VALUES (
  '33333333-3333-4333-8333-333333333333',
  '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
  'finance_operators', 1)
ON CONFLICT (id) DO NOTHING;

INSERT INTO "authorization".group_members (group_id, user_id)
VALUES ('33333333-3333-4333-8333-333333333333', '11111111-1111-4111-8111-111111111111')
ON CONFLICT (group_id, user_id) DO NOTHING;

-- ── 7. Service Account + machine OAuth client ────────────────────────────────
INSERT INTO identity.service_accounts (id, tenant_id, brand_id, technical_name, description, status, version)
VALUES (
  '55555555-5555-4555-8555-555555555555',
  '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
  'b1a2b3c4-d5e6-47a8-89c0-d1e2f3a4b5c6',
  'billing-worker', 'Machine identity for the billing pipeline', 'Active', 1)
ON CONFLICT (id) DO NOTHING;

-- client_secret_hash is bcrypt of "ClientSecret456".
-- Use with: POST /oauth/v1/token grant_type=client_credentials.
INSERT INTO identity.client_credentials (id, service_account_id, client_id, client_secret_hash, redirect_uris, allowed_scopes, version)
VALUES (
  '66666666-6666-4666-8666-666666666666',
  '55555555-5555-4555-8555-555555555555',
  'svc_billing_worker',
  '$2a$10$sHODFiVkX/uuoXTWEjZY3uJV5zNRWRsUgz7g2hHDiOhQawfVvUucS',
  ARRAY['https://app.acme.com/callback']::text[],
  ARRAY['billing:read','billing:write']::text[],
  1)
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification summary ─────────────────────────────────────────────────────
\echo 'Seed applied. Row counts:'
SELECT 'tenants'      AS entity, count(*) FROM tenancy.tenants                WHERE id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'brands',        count(*) FROM tenancy.brands                WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'users',         count(*) FROM identity.users                WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'credentials',   count(*) FROM credential.authenticators     WHERE identity_id IN ('11111111-1111-4111-8111-111111111111','9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d')
UNION ALL SELECT 'roles',         count(*) FROM "authorization".roles         WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'groups',        count(*) FROM "authorization".groups        WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'group_members', count(*) FROM "authorization".group_members WHERE group_id = '33333333-3333-4333-8333-333333333333'
UNION ALL SELECT 'svc_accounts',  count(*) FROM identity.service_accounts     WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'oauth_clients', count(*) FROM identity.client_credentials   WHERE client_id = 'svc_billing_worker';
