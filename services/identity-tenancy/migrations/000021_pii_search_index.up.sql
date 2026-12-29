-- Finding a customer by name, email or phone without reading anyone's details
-- (closure item 11). digest is an HMAC made by Vault with a key of the tenant's
-- own, so this table alone does not give a detail back, nor lets one be guessed.
-- Names are kept word by word. A subject's rows are deleted when it is erased.
CREATE TABLE IF NOT EXISTS pii_vault.search_index (
    id                     UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              UUID         NOT NULL,
    subject_ref            UUID         NOT NULL REFERENCES pii_vault.subjects(id) ON DELETE RESTRICT,
    pii_token              UUID         NOT NULL REFERENCES pii_vault.records(pii_token) ON DELETE RESTRICT,
    field                  VARCHAR(10)  NOT NULL CHECK (field IN ('name','email','phone')),
    digest                 VARCHAR(200) NOT NULL,
    data_residency_region  VARCHAR(50)  NOT NULL DEFAULT 'us-east-1',
    created_at             TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_pii_search UNIQUE (pii_token, field, digest)
);
CREATE INDEX IF NOT EXISTS idx_pii_search_digest ON pii_vault.search_index (tenant_id, field, digest);
CREATE INDEX IF NOT EXISTS idx_pii_search_subject ON pii_vault.search_index (subject_ref);
ALTER TABLE pii_vault.search_index ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON pii_vault.search_index
    USING (tenant_id = current_setting('app.current_tenant_id', true)::uuid);
COMMENT ON TABLE pii_vault.search_index IS 'owner:identity-tenancy | class:B | data_residency:required | pii:KEYED DIGEST (ZN-ADR-013)';

-- Catalog entries only, as in 000018: they let the role picker grant the actions.
INSERT INTO "authorization".permissions (id, name, action, resource_pattern, group_label, description)
SELECT v.id::uuid, v.name, v.action, '*', 'customer', v.description
FROM (VALUES
    ('e2100000-0000-4021-8021-000000000001', 'Search Customers', 'customer:search', 'Find a customer by name, email, phone, account, bill, order or SIM. Every search is logged'),
    ('e2100000-0000-4021-8021-000000000002', 'View Contact Details', 'customer:contact:read', 'See a customer''s contact details, masked'),
    ('e2100000-0000-4021-8021-000000000003', 'Manage Contact Details', 'customer:contact:manage', 'Add, change and confirm a customer''s contact details'),
    ('e2100000-0000-4021-8021-000000000004', 'Open Customer Page', 'customer:record:read', 'See a customer''s lines, bills, payments and orders after checking their identity'),
    ('e2100000-0000-4021-8021-000000000005', 'Open Customer Page Without Check', 'customer:record:without-check', 'Open the customer page when the customer is not there, giving a reason. Logged'),
    ('e2100000-0000-4021-8021-000000000006', 'Change Customer Lines', 'customer:line:change', 'Suspend, resume and turn off a customer''s line, and give it a new SIM or plan, on the customer page'),
    ('e2100000-0000-4021-8021-000000000007', 'View Support Tickets', 'customer:ticket:read', 'See support tickets. Account details in them are shown only after the identity check'),
    ('e2100000-0000-4021-8021-000000000008', 'Work On Support Tickets', 'customer:ticket:write', 'Open, take, answer and solve support tickets'),
    ('e2100000-0000-4021-8021-000000000009', 'Manage Support Tickets', 'customer:ticket:manage', 'Give tickets to other staff, take words out of a ticket, and set the queues and time targets')
) AS v(id, name, action, description)
WHERE NOT EXISTS (SELECT 1 FROM "authorization".permissions p WHERE LOWER(p.action) = v.action);
