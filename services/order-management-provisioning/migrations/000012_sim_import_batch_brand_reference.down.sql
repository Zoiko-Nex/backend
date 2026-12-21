-- Fails, changing nothing, if two brands of one tenant have since used the
-- same batch reference: the old per-tenant index cannot hold them.
CREATE UNIQUE INDEX IF NOT EXISTS uq_sim_import_batch_reference
    ON ordering.sim_import_batches (tenant_id, batch_reference) WHERE deleted_at IS NULL;

DROP INDEX IF EXISTS ordering.uq_sim_import_batch_brand_reference;
