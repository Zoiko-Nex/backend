-- Catalog entries only, as in 000018: they let the role picker grant work on
-- privacy requests (customer-account 000019).
INSERT INTO "authorization".permissions (id, name, action, resource_pattern, group_label, description)
SELECT v.id::uuid, v.name, v.action, '*', 'customer', v.description
FROM (VALUES
    ('e2500000-0000-4025-8025-000000000001', 'Work On Privacy Requests', 'customer:privacy:manage', 'Record a customer''s request for a copy of their data or its erasure, make the copy, and close or refuse the request'),
    ('e2500000-0000-4025-8025-000000000002', 'Approve Erasure', 'customer:privacy:approve', 'Erase a customer''s personal details, place and lift legal holds, and choose if a second person is needed')
) AS v(id, name, action, description)
WHERE NOT EXISTS (SELECT 1 FROM "authorization".permissions p WHERE LOWER(p.action) = v.action);
