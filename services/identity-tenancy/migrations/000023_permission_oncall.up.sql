-- Catalog entries only, as in 000018: they let the role picker grant working on
-- incidents and keeping the on-call rota (integration-ecosystem 000041).
INSERT INTO "authorization".permissions (id, name, action, resource_pattern, group_label, description)
SELECT v.id::uuid, v.name, v.action, '*', 'integration', v.description
FROM (VALUES
    ('e2300000-0000-4023-8023-000000000001', 'Work On Incidents', 'integration:incident:write', 'Take, resolve and close incidents. Taking one stops its on-call alerts'),
    ('e2300000-0000-4023-8023-000000000002', 'View On-Call Rota', 'integration:oncall:read', 'See who is on call, with their phone and email'),
    ('e2300000-0000-4023-8023-000000000003', 'Manage On-Call Rota', 'integration:oncall:write', 'Add people and shifts, and switch on-call alerts on or off')
) AS v(id, name, action, description)
WHERE NOT EXISTS (SELECT 1 FROM "authorization".permissions p WHERE LOWER(p.action) = v.action);
