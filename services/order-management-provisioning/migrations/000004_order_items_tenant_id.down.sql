-- Reverses 000004_order_items_tenant_id.up.sql. The original order_id foreign
-- key from 000001 is untouched by either direction.

DROP INDEX IF EXISTS ordering.idx_order_items_tenant_order;

ALTER TABLE ordering.order_items
    DROP CONSTRAINT IF EXISTS fk_order_items_order_tenant;

ALTER TABLE ordering.orders
    DROP CONSTRAINT IF EXISTS uq_orders_order_tenant;

ALTER TABLE ordering.order_items
    DROP COLUMN IF EXISTS tenant_id;
