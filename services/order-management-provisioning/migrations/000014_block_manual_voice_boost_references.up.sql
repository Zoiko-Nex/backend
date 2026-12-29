-- Block manually supplied DriverX Voice Boost SKUs as carrier references
-- (issue #226).
--
-- DXT0001 and DXT0002 are internal SKUs of the DriverX Voice Boost add-ons.
-- They are never a carrier plan reference or a billing reference, so a
-- product fulfilment route carrying one was entered by hand and must never
-- drive an activation. The activation usecase refuses such a route and never
-- sends such a reference; this constraint stops the route being registered
-- at all.
--
-- Added NOT VALID: existing rows are not checked, so the migration cannot fail
-- on old data. PostgreSQL still applies the check whenever a row is inserted
-- or updated. RETIRED rows are exempt so a route registered before this
-- migration can still be retired (routes are otherwise immutable, 000008).
ALTER TABLE ordering.product_fulfilment_routes
    ADD CONSTRAINT chk_route_references_not_internal_sku CHECK (
        status = 'RETIRED'
        OR (    upper(btrim(plan_reference))    NOT IN ('DXT0001', 'DXT0002')
            AND upper(btrim(billing_reference)) NOT IN ('DXT0001', 'DXT0002'))
    ) NOT VALID;
