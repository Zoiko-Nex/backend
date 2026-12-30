-- Catalog entry only, as in 000026: it lets the role picker grant seeing
-- customers' records without an identity check (closure item 12).
INSERT INTO "authorization".permissions (id, name, action, resource_pattern, group_label, description)
SELECT 'e2800000-0000-4028-8028-000000000001'::uuid, 'Work On Customer Records', 'customer:record:back-office', '*', 'customer',
       'See customers'' bills, payments, orders, lines and usage without the customer, for billing, fulfilment and collections work. Not for support staff: they use the customer page after an identity check. Every view is logged'
WHERE NOT EXISTS (SELECT 1 FROM "authorization".permissions p WHERE LOWER(p.action) = 'customer:record:back-office');
