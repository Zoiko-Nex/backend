-- SIM import batches belong to one brand (backend #192).
--
-- A batch reference was unique per tenant, so staging a reference another
-- brand of the same tenant had used was refused with a conflict, which told
-- the caller that the other brand's batch existed. References are now unique
-- per tenant and brand: every batch read and decision is scoped to the
-- caller's brand, and another brand's batch is simply not found.
--
-- Any data valid under the old index is valid under the new one (it is
-- narrower), so this cannot fail on existing rows.

CREATE UNIQUE INDEX IF NOT EXISTS uq_sim_import_batch_brand_reference
    ON ordering.sim_import_batches (tenant_id, brand_id, batch_reference) WHERE deleted_at IS NULL;

DROP INDEX IF EXISTS ordering.uq_sim_import_batch_reference;
