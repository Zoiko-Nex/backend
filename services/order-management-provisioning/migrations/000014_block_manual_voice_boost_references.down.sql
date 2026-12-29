-- Removes the issue #226 check on product fulfilment route references (000014).
ALTER TABLE ordering.product_fulfilment_routes
    DROP CONSTRAINT IF EXISTS chk_route_references_not_internal_sku;
