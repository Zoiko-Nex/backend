-- Migration: 000004_order_items_tenant_id.up.sql
-- Service: order-management-provisioning
-- P0-1 tenant isolation / CLAUDE.md §14 ("tenant_id on every table").
--
-- ordering.order_items was the only tenant-owned OMP table without its own
-- tenant_id: an item's tenant could only be inferred by joining to its order, so
-- item queries could not be tenant-filtered on their own. This adds the column,
-- backfills it from the owning order, and then makes the database guarantee that
-- an item's tenant always equals its order's tenant.
--
-- golang-migrate sends this file as one multi-statement simple query, which
-- PostgreSQL runs as a single implicit transaction: either every step below
-- applies or none does.
--
-- This migration does NOT enable row-level security.

-- 1. Add the column nullable so existing rows can be backfilled.
ALTER TABLE ordering.order_items
    ADD COLUMN IF NOT EXISTS tenant_id UUID;

-- 2. Backfill from the owning order. order_items.order_id already has a foreign
--    key to ordering.orders, so every existing item has an order to copy from.
UPDATE ordering.order_items AS oi
SET    tenant_id = o.tenant_id
FROM   ordering.orders AS o
WHERE  o.order_id = oi.order_id
  AND  oi.tenant_id IS NULL;

-- 3. Refuse to continue if any row could not be backfilled, rather than guess a
--    tenant or delete data. The whole migration rolls back.
DO $$
DECLARE
    unresolved BIGINT;
BEGIN
    SELECT count(*) INTO unresolved FROM ordering.order_items WHERE tenant_id IS NULL;
    IF unresolved > 0 THEN
        RAISE EXCEPTION
            'order_items tenant backfill incomplete: % row(s) have no owning order tenant; migration rolled back',
            unresolved;
    END IF;
END $$;

-- 4. Enforce after the backfill.
ALTER TABLE ordering.order_items
    ALTER COLUMN tenant_id SET NOT NULL;

-- 5. An item's tenant must be its order's tenant. A composite foreign key needs a
--    unique target; order_id is already the primary key, so (order_id, tenant_id)
--    is trivially unique and this only adds the index the reference needs.
ALTER TABLE ordering.orders
    ADD CONSTRAINT uq_orders_order_tenant UNIQUE (order_id, tenant_id);

ALTER TABLE ordering.order_items
    ADD CONSTRAINT fk_order_items_order_tenant
    FOREIGN KEY (order_id, tenant_id)
    REFERENCES ordering.orders (order_id, tenant_id);

-- 6. Every item read is now (tenant_id, order_id) or (tenant_id, order_item_id).
CREATE INDEX IF NOT EXISTS idx_order_items_tenant_order
    ON ordering.order_items (tenant_id, order_id);

COMMENT ON COLUMN ordering.order_items.tenant_id IS
    'P0-1: owning tenant. Backfilled from ordering.orders in 000004; fk_order_items_order_tenant keeps it equal to the order''s tenant.';
