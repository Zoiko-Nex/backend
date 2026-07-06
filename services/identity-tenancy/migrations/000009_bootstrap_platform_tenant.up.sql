-- ─────────────────────────────────────────────────────────────────────────────
-- Structural seed for the platform-level "bootstrap super-admin" feature
-- (see services/identity-tenancy/BOOTSTRAP.md and
-- internal/bootstrap/superadmin.go).
--
-- Creates ONE platform tenant + brand representing "ZoikoNex Platform /
-- Internal Ops", plus a `super_admin` role scoped to that tenant. IDs are
-- DB-generated (gen_random_uuid(), same as every other tenant/brand/role) —
-- nothing here is a hardcoded/allocated UUID. The row is found again later,
-- by both this migration (on rerun) and by the Go bootstrap code at
-- startup, via its stable business key: domain_suffix = 'platform.zoikonex.io'
-- (tenants.domain_suffix already has a unique index — migration 000001).
--
-- No password or user rows are created here. The actual super-admin user,
-- credential and role binding (an access_policies row, per the mechanism
-- used everywhere else in this service — see repository.go /
-- authorization.go) are reconciled at runtime, per-environment, by
-- internal/bootstrap/superadmin.go from env-supplied credentials, only when
-- BOOTSTRAP_SUPERADMIN_ENABLED=true.
--
-- Well-known business keys (MUST match the defaults in
-- internal/config/config.go — override both together if you change them):
--   Platform tenant domain_suffix : platform.zoikonex.io
--   Platform brand code_name      : platform-ops
--   super_admin role name         : super_admin
--
-- Idempotent: safe to run multiple times.
-- ─────────────────────────────────────────────────────────────────────────────

DO $$
DECLARE
  v_tenant_id UUID;
BEGIN
  SELECT id INTO v_tenant_id
    FROM tenancy.tenants
   WHERE LOWER(domain_suffix) = LOWER('platform.zoikonex.io');

  IF v_tenant_id IS NULL THEN
    INSERT INTO tenancy.tenants (name, domain_suffix, status, version)
    VALUES ('ZoikoNex Platform / Internal Ops', 'platform.zoikonex.io', 'Active', 1)
    RETURNING id INTO v_tenant_id;
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM tenancy.brands
     WHERE tenant_id = v_tenant_id AND LOWER(code_name) = LOWER('platform-ops')
  ) THEN
    INSERT INTO tenancy.brands (tenant_id, name, code_name)
    VALUES (v_tenant_id, 'ZoikoNex Platform Ops', 'platform-ops');
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM "authorization".roles
     WHERE tenant_id = v_tenant_id AND LOWER(name) = LOWER('super_admin')
  ) THEN
    INSERT INTO "authorization".roles (tenant_id, name, description, version)
    VALUES (
      v_tenant_id,
      'super_admin',
      'Platform-level super-administrator role. Bound to the env-configured bootstrap super-admin user at service startup via an access_policies row (see internal/bootstrap/superadmin.go); this row is descriptive only and carries no direct enforcement link.',
      1
    );
  END IF;
END $$;
