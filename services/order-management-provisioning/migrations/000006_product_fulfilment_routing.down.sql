-- Migration: 000006_product_fulfilment_routing.down.sql
-- Reverses 000006_product_fulfilment_routing.up.sql.

DROP INDEX IF EXISTS ordering.uq_provisioning_routed_order_product;
DROP TRIGGER IF EXISTS trg_provisioning_policy_immutable ON ordering.provisioning_records;
DROP FUNCTION IF EXISTS ordering.provisioning_policy_immutable();
ALTER TABLE ordering.provisioning_records
    DROP CONSTRAINT IF EXISTS fk_provisioning_routing_policy_tenant;
ALTER TABLE ordering.provisioning_records
    DROP COLUMN IF EXISTS routing_policy_id;

DROP TRIGGER IF EXISTS trg_product_route_no_delete ON ordering.product_fulfilment_routes;
DROP FUNCTION IF EXISTS ordering.product_route_no_delete();
DROP TRIGGER IF EXISTS trg_product_route_immutable ON ordering.product_fulfilment_routes;
DROP FUNCTION IF EXISTS ordering.product_route_immutable();
DROP TABLE IF EXISTS ordering.product_fulfilment_routes;

DROP TABLE IF EXISTS ordering.fulfilment_routing_enrolments;
