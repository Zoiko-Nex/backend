-- One holder per physical SIM (backend #192).
--
-- Until now an ICCID was unique only within a tenant (idx_sim_iccid_tenant).
-- Imports kept it unique across tenants by taking one transaction lock per
-- ICCID, which exhausts PostgreSQL's shared lock table on large batches
-- ("out of shared memory" well below the 50,000-row batch limit) and which the
-- legacy POST /v1/sims never took. This index makes the database itself hold
-- each ICCID for exactly one SIM record: one tenant and one brand. Concurrent
-- inserts of one ICCID wait for each other and the second finds the first.
--
-- The key is the ICCID without spaces and dashes, upper-cased, so the forms
-- the APIs accept ("8901 2601 ..." and "89012601...") are one key. Soft-deleted
-- records keep their ICCID, as they always have under idx_sim_iccid_tenant.
--
-- Nothing is deleted, merged or reassigned. If any ICCID is already held by
-- more than one record (in different tenants or brands, or written twice in
-- different forms), this migration stops before changing anything and names
-- the remediation. golang-migrate then marks version 11 dirty: resolve every
-- reported ICCID with the owning tenants, then `migrate force 10` and
-- `migrate up`. Find them with (prints the last four digits only):
--
--   SELECT right(k, 4) AS iccid_last4, count(*) AS records,
--          count(DISTINCT tenant_id) AS tenants, count(DISTINCT brand_id) AS brands
--     FROM (SELECT upper(regexp_replace(iccid, '[[:space:]-]', '', 'g')) AS k,
--                  tenant_id, brand_id FROM ordering.sim_records) s
--    GROUP BY k HAVING count(*) > 1;

DO $$
DECLARE
    conflicts INT;
BEGIN
    SELECT count(*) INTO conflicts
      FROM (SELECT 1
              FROM ordering.sim_records
             GROUP BY upper(regexp_replace(iccid, '[[:space:]-]', '', 'g'))
            HAVING count(*) > 1) d;
    IF conflicts > 0 THEN
        RAISE EXCEPTION 'migration 000011: % ICCID(s) are held by more than one SIM record; nothing was changed', conflicts
            USING HINT = 'Resolve each with the owning tenants (the query is in this migration''s header), then migrate force 10 and migrate up. Never delete or reassign a record without the owners'' decision.';
    END IF;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS uq_sim_records_iccid_global
    ON ordering.sim_records ((upper(regexp_replace(iccid, '[[:space:]-]', '', 'g'))));
