-- Register the domain actions that services now check (backend PR #127,
-- issue #117) so the role and group permission picker can grant them.
--
-- Like 000017, a catalog row only makes the action visible in
-- GET /v1/permissions; grants live in access policies. Tenant and platform
-- admins already pass these checks. Fixed ids keep the insert idempotent and
-- let the down migration remove exactly these rows.
INSERT INTO "authorization".permissions (id, name, action, resource_pattern, group_label, description)
SELECT v.id::uuid, v.name, v.action, '*', v.group_label, v.description
FROM (VALUES
    ('e1800000-0000-4018-8018-000000000001', 'View Fraud Cases', 'fraud:read', 'fraud', 'Read fraud cases, risk signals and fraud rules'),
    ('e1800000-0000-4018-8018-000000000002', 'Manage Fraud Cases', 'fraud:write', 'fraud', 'Open, investigate and resolve fraud cases; ingest signals; change fraud rules'),
    ('e1800000-0000-4018-8018-000000000003', 'View Regulatory Exports', 'reporting:read', 'reporting', 'Read regulatory exports'),
    ('e1800000-0000-4018-8018-000000000004', 'Manage Regulatory Exports', 'reporting:write', 'reporting', 'Create, mark ready, submit, acknowledge and fail regulatory exports'),
    ('e1800000-0000-4018-8018-000000000005', 'View Usage', 'usage:read', 'usage', 'Read normalised and rated usage and the suspense queue'),
    ('e1800000-0000-4018-8018-000000000006', 'Manage Usage', 'usage:write', 'usage', 'Ingest usage, rate records, and review, write off or recycle suspense'),
    ('e1800000-0000-4018-8018-000000000007', 'View Balances', 'rating:read', 'rating', 'Read balance accounts and prepaid reservations'),
    ('e1800000-0000-4018-8018-000000000008', 'Manage Charging', 'rating:write', 'rating', 'Create balance accounts, reserve and debit prepaid balance, rate postpaid usage'),
    ('e1800000-0000-4018-8018-000000000009', 'Record Evidence', 'evidence:write', 'evidence', 'Append evidence records from the console (services append over gRPC)'),
    ('e1800000-0000-4018-8018-000000000010', 'Manage Connectors', 'integration:connector:write', 'integration', 'Register, suspend and retire connectors; register operations'),
    ('e1800000-0000-4018-8018-000000000011', 'Manage Webhook Listeners', 'integration:hub:write', 'integration', 'Add, change, delete and rotate secrets of outbound webhook listeners'),
    ('e1800000-0000-4018-8018-000000000012', 'Add to Dead-Letter Queue', 'integration:dlq:write', 'integration', 'Put a record on the integration dead-letter queue')
) AS v(id, name, action, group_label, description)
WHERE NOT EXISTS (
    SELECT 1 FROM "authorization".permissions p WHERE LOWER(p.action) = LOWER(v.action)
);
