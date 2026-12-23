-- Register the read and write actions the 11 domain services now check
-- exactly (backend #117, audit item A6): GET routes need "<domain>:read",
-- every other method "<domain>:write". A "<domain>:*" grant passes both, so
-- existing grants keep working; these rows let the role and group permission
-- picker grant read-only or write access.
--
-- Like 000018, a catalog row only makes the action visible in
-- GET /v1/permissions; grants live in access policies. Fixed ids keep the
-- insert idempotent and let the down migration remove exactly these rows.
INSERT INTO "authorization".permissions (id, name, action, resource_pattern, group_label, description)
SELECT v.id::uuid, v.name, v.action, '*', v.group_label, v.description
FROM (VALUES
    ('e1900000-0000-4019-8019-000000000001', 'View Billing', 'billing:read', 'billing', 'Read invoices, credit notes and bill cycles'),
    ('e1900000-0000-4019-8019-000000000002', 'Manage Billing', 'billing:write', 'billing', 'Create and change invoices, credit notes and bill cycles'),
    ('e1900000-0000-4019-8019-000000000003', 'View KYC', 'kyc:read', 'kyc', 'Read KYC checks'),
    ('e1900000-0000-4019-8019-000000000004', 'Manage KYC', 'kyc:write', 'kyc', 'Create and change KYC checks'),
    ('e1900000-0000-4019-8019-000000000005', 'View Customer Accounts', 'customer:read', 'customer', 'Read customers, parties, accounts and line protections'),
    ('e1900000-0000-4019-8019-000000000006', 'Manage Customer Accounts', 'customer:write', 'customer', 'Create and change customers, parties, accounts and line protections'),
    ('e1900000-0000-4019-8019-000000000007', 'View Dunning & Disputes', 'dunning:read', 'dunning', 'Read dunning cases and disputes'),
    ('e1900000-0000-4019-8019-000000000008', 'Manage Dunning & Disputes', 'dunning:write', 'dunning', 'Create and change dunning cases and disputes'),
    ('e1900000-0000-4019-8019-000000000009', 'View Finance Ledger', 'finance:read', 'finance', 'Read journal entries, ledger lines and reconciliation'),
    ('e1900000-0000-4019-8019-000000000010', 'Manage Finance Ledger', 'finance:write', 'finance', 'Create and change journal entries, ledger lines and reconciliation'),
    ('e1900000-0000-4019-8019-000000000011', 'View Orders', 'order:read', 'order', 'Read orders, activations and provisioning'),
    ('e1900000-0000-4019-8019-000000000012', 'Manage Orders', 'order:write', 'order', 'Create and change orders, activations and provisioning'),
    ('e1900000-0000-4019-8019-000000000013', 'View Partner Settlement', 'partner:read', 'partner', 'Read partner cost lines, settlement runs and settlement disputes'),
    ('e1900000-0000-4019-8019-000000000014', 'Manage Partner Settlement', 'partner:write', 'partner', 'Create and change partner cost lines, settlement runs and settlement disputes'),
    ('e1900000-0000-4019-8019-000000000015', 'View Payments', 'payments:read', 'payments', 'Read payment intents, refunds and settlements'),
    ('e1900000-0000-4019-8019-000000000016', 'Manage Payments', 'payments:write', 'payments', 'Create and change payment intents, refunds and settlements'),
    ('e1900000-0000-4019-8019-000000000017', 'View Product Catalogue', 'catalogue:read', 'catalogue', 'Read products, offers and price rules'),
    ('e1900000-0000-4019-8019-000000000018', 'Manage Product Catalogue', 'catalogue:write', 'catalogue', 'Create and change products, offers and price rules'),
    ('e1900000-0000-4019-8019-000000000019', 'View Revenue Assurance', 'revenueAssurance:read', 'revenueAssurance', 'Read reconciliation runs, leakage cases and assurance rules'),
    ('e1900000-0000-4019-8019-000000000020', 'Manage Revenue Assurance', 'revenueAssurance:write', 'revenueAssurance', 'Create and change reconciliation runs, leakage cases and assurance rules'),
    ('e1900000-0000-4019-8019-000000000021', 'View Tax', 'tax:read', 'tax', 'Read jurisdiction policies, tax decisions and exemptions'),
    ('e1900000-0000-4019-8019-000000000022', 'Manage Tax', 'tax:write', 'tax', 'Create and change jurisdiction policies, tax decisions and exemptions')
) AS v(id, name, action, group_label, description)
WHERE NOT EXISTS (
    SELECT 1 FROM "authorization".permissions p WHERE LOWER(p.action) = LOWER(v.action)
);
