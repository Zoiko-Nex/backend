DROP TABLE IF EXISTS ordering.order_activations;

DROP INDEX IF EXISTS ordering.uq_sim_live_provisioning;
DROP INDEX IF EXISTS ordering.idx_sim_reservable;

ALTER TABLE ordering.sim_records
    DROP CONSTRAINT IF EXISTS chk_sim_provider_verification;

ALTER TABLE ordering.sim_records
    DROP COLUMN IF EXISTS reserved_at,
    DROP COLUMN IF EXISTS import_batch_ref,
    DROP COLUMN IF EXISTS provider_verification_ref,
    DROP COLUMN IF EXISTS provider_verified_by,
    DROP COLUMN IF EXISTS provider_verified_at,
    DROP COLUMN IF EXISTS provider_verification;

-- Restore 000006's immutability rule before its new columns go.
CREATE OR REPLACE FUNCTION ordering.product_route_immutable()
RETURNS TRIGGER AS $$
BEGIN
    IF NEW.tenant_id        IS DISTINCT FROM OLD.tenant_id
       OR NEW.brand_id         IS DISTINCT FROM OLD.brand_id
       OR NEW.product_id       IS DISTINCT FROM OLD.product_id
       OR NEW.fulfilment_route IS DISTINCT FROM OLD.fulfilment_route
       OR NEW.supplier_code    IS DISTINCT FROM OLD.supplier_code
       OR NEW.manual_task_type IS DISTINCT FROM OLD.manual_task_type THEN
        RAISE EXCEPTION 'product fulfilment route % is immutable: retire it and register a new one',
            OLD.route_policy_id;
    END IF;
    IF OLD.status = 'RETIRED' AND NEW.status <> 'RETIRED' THEN
        RAISE EXCEPTION 'product fulfilment route % is retired and cannot be reactivated', OLD.route_policy_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

ALTER TABLE ordering.product_fulfilment_routes
    DROP COLUMN IF EXISTS billing_reference,
    DROP COLUMN IF EXISTS plan_reference;
