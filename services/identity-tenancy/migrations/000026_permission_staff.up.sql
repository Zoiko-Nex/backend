-- Catalog entry only, as in 000025: it lets the role picker grant suspending staff.
INSERT INTO "authorization".permissions (id, name, action, resource_pattern, group_label, description)
SELECT 'e2600000-0000-4026-8026-000000000001'::uuid, 'Suspend And Restore Staff', 'tenant:user:manage', '*', 'tenant',
       'Suspend and restore staff accounts, and turn off a lost second factor'
WHERE NOT EXISTS (SELECT 1 FROM "authorization".permissions p WHERE LOWER(p.action) = 'tenant:user:manage');
