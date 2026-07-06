-- Reverses 000009_bootstrap_platform_tenant.up.sql.
-- Looked up by the same stable business key used to create it (no
-- hardcoded IDs). Deleting the tenant cascades to its brand
-- (tenancy.brands has ON DELETE CASCADE on tenant_id); roles is not a
-- foreign-keyed child of tenants, so it's deleted explicitly first.

DO $$
DECLARE
  v_tenant_id UUID;
BEGIN
  SELECT id INTO v_tenant_id
    FROM tenancy.tenants
   WHERE LOWER(domain_suffix) = LOWER('platform.zoikonex.io');

  IF v_tenant_id IS NOT NULL THEN
    DELETE FROM "authorization".roles
     WHERE tenant_id = v_tenant_id AND LOWER(name) = LOWER('super_admin');

    DELETE FROM tenancy.tenants WHERE id = v_tenant_id;
  END IF;
END $$;
