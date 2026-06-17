-- ─────────────────────────────────────────────────────────────────────────────
-- customer-account — Production-shaped seed data
--
-- Populates ONE fully-formed tenant ("Acme Telecom") that lines up with the
-- identity-tenancy seed, so a JWT minted by identity-tenancy carries a tenant_id
-- this data is scoped to. After the gateway strips the `ten_`/`brnd_` display
-- prefixes, the token resolves to:
--     tenant_id = 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d
--     brand_id  = 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- It seeds the full Party → Customer → Account graph plus contacts, addresses,
-- a customer relationship, preferences and a couple of outbox events — every row
-- on a FIXED UUID so the frontend and tests can reference them deterministically
-- (see SEED.md).
--
-- ZN-ADR-013 (PII Vault): customer.parties holds NO raw PII. Names/DOB live in
-- the identity-tenancy PII vault; here we store only the opaque `pii_token` UUID.
-- ZN-ADR-011 (Exact money): credit limits are integer minor units + currency,
-- never floats.
--
-- Idempotent: safe to run multiple times. Re-running will not duplicate rows.
--
-- Apply with:
--   psql "$POSTGRES_DSN" -f seed/seed.sql
-- or (no psql installed) via the pgx runner:
--   go run ./seed
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── 1. Parties (PII vaulted — pii_token only, ZN-ADR-013) ─────────────────────
-- 1a. Individual retail subscriber.
INSERT INTO customer.parties
    (party_id, tenant_id, brand_id, pii_token, party_type, status,
     data_residency_region, jurisdiction_code, version, source_system,
     correlation_id, created_by)
VALUES (
    'aa000001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
    '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'f1110001-0000-4000-8000-000000000001',  -- vault reference (identity-tenancy /v1/pii)
    'INDIVIDUAL', 'ACTIVE',
    'us-east-1', 'US-CA', 1, 'seed',
    'seed-corr-party-1', 'seed')
ON CONFLICT (party_id) DO UPDATE SET status = EXCLUDED.status, pii_token = EXCLUDED.pii_token;

-- 1b. Business party (enterprise customer's legal entity).
INSERT INTO customer.parties
    (party_id, tenant_id, brand_id, pii_token, party_type, status,
     data_residency_region, jurisdiction_code, version, source_system,
     correlation_id, created_by)
VALUES (
    'aa000002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
    '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'f1110002-0000-4000-8000-000000000002',
    'BUSINESS', 'ACTIVE',
    'us-east-1', 'US-NY', 1, 'seed',
    'seed-corr-party-2', 'seed')
ON CONFLICT (party_id) DO UPDATE SET status = EXCLUDED.status, pii_token = EXCLUDED.pii_token;

-- ── 2. Customers ──────────────────────────────────────────────────────────────
-- 2a. Retail customer, ACTIVE + KYC APPROVED — happy-path reads.
INSERT INTO customer.customers
    (customer_id, party_id, tenant_id, brand_id, customer_type, segment,
     risk_level, lifecycle_status, kyc_status,
     data_residency_region, jurisdiction_code, version, source_system,
     correlation_id, created_by)
VALUES (
    'cc000001-0000-4000-8000-000000000001',
    'aa000001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
    '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'RETAIL', 'CONSUMER_PREMIUM',
    'STANDARD', 'ACTIVE', 'APPROVED',
    'us-east-1', 'US-CA', 1, 'seed',
    'seed-corr-cust-1', 'seed')
ON CONFLICT (customer_id) DO UPDATE
    SET lifecycle_status = EXCLUDED.lifecycle_status, kyc_status = EXCLUDED.kyc_status;

-- 2b. Enterprise customer, DRAFT + KYC PENDING — exercise the lifecycle actions
--     (SUBMIT_KYC → ACTIVATE → SUSPEND → TERMINATE) without disturbing 2a.
INSERT INTO customer.customers
    (customer_id, party_id, tenant_id, brand_id, customer_type, segment,
     risk_level, lifecycle_status, kyc_status,
     data_residency_region, jurisdiction_code, version, source_system,
     correlation_id, created_by)
VALUES (
    'cc000002-0000-4000-8000-000000000002',
    'aa000002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
    '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'ENTERPRISE', 'B2B_MID_MARKET',
    'STANDARD', 'DRAFT', 'PENDING',
    'us-east-1', 'US-NY', 1, 'seed',
    'seed-corr-cust-2', 'seed')
ON CONFLICT (customer_id) DO UPDATE
    SET lifecycle_status = EXCLUDED.lifecycle_status, kyc_status = EXCLUDED.kyc_status;

-- ── 3. Accounts (exact money — minor units + currency, ZN-ADR-011) ────────────
-- 3a. Retail account, ACTIVE, $500.00 credit limit (50000 minor units USD).
INSERT INTO customer.accounts
    (account_id, customer_id, tenant_id, brand_id, account_number, account_type,
     currency_code, account_status, credit_limit_minor_units, credit_limit_currency_code,
     data_residency_region, jurisdiction_code, version, source_system,
     correlation_id, created_by)
VALUES (
    'ac000001-0000-4000-8000-000000000001',
    'cc000001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
    '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'ACC-1001', 'RETAIL',
    'USD', 'ACTIVE', 50000, 'USD',
    'us-east-1', 'US-CA', 1, 'seed',
    'seed-corr-acct-1', 'seed')
ON CONFLICT (account_number, tenant_id) DO UPDATE SET account_status = EXCLUDED.account_status;

-- 3b. Enterprise parent account, ACTIVE, $250,000.00 credit limit.
INSERT INTO customer.accounts
    (account_id, customer_id, tenant_id, brand_id, account_number, account_type,
     currency_code, account_status, credit_limit_minor_units, credit_limit_currency_code,
     data_residency_region, jurisdiction_code, version, source_system,
     correlation_id, created_by)
VALUES (
    'ac000002-0000-4000-8000-000000000002',
    'cc000002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
    '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'ACC-2001', 'ENTERPRISE',
    'USD', 'ACTIVE', 25000000, 'USD',
    'us-east-1', 'US-NY', 1, 'seed',
    'seed-corr-acct-2', 'seed')
ON CONFLICT (account_number, tenant_id) DO UPDATE SET account_status = EXCLUDED.account_status;

-- 3c. Enterprise CHILD account (department sub-account) parented to 3b.
INSERT INTO customer.accounts
    (account_id, customer_id, tenant_id, brand_id, account_number, account_type,
     currency_code, account_status, credit_limit_minor_units, credit_limit_currency_code,
     parent_account_id,
     data_residency_region, jurisdiction_code, version, source_system,
     correlation_id, created_by)
VALUES (
    'ac000003-0000-4000-8000-000000000003',
    'cc000002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
    '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'ACC-2001-DEPT-A', 'DEPARTMENT',
    'USD', 'ACTIVE', 1000000, 'USD',
    'ac000002-0000-4000-8000-000000000002',
    'us-east-1', 'US-NY', 1, 'seed',
    'seed-corr-acct-3', 'seed')
ON CONFLICT (account_number, tenant_id) DO UPDATE SET account_status = EXCLUDED.account_status;

-- ── 4. Contact methods (Class B PII, vaulted at app layer — here values are demo) ─
INSERT INTO customer.contact_methods
    (contact_method_id, party_id, contact_type, contact_value, is_primary, is_verified,
     data_residency_region, correlation_id, source_system)
VALUES
    ('cd000001-0000-4000-8000-000000000001', 'aa000001-0000-4000-8000-000000000001',
     'EMAIL', 'subscriber@example.com', TRUE, TRUE, 'us-east-1', 'seed-corr-contact-1', 'seed'),
    ('cd000002-0000-4000-8000-000000000002', 'aa000001-0000-4000-8000-000000000001',
     'MOBILE', '+14155550101', FALSE, TRUE, 'us-east-1', 'seed-corr-contact-2', 'seed'),
    ('cd000003-0000-4000-8000-000000000003', 'aa000002-0000-4000-8000-000000000002',
     'EMAIL', 'billing@acme-enterprise.example', TRUE, TRUE, 'us-east-1', 'seed-corr-contact-3', 'seed')
ON CONFLICT (contact_method_id) DO NOTHING;

-- ── 5. Addresses ──────────────────────────────────────────────────────────────
INSERT INTO customer.addresses
    (address_id, party_id, address_type, country_code, state, city, postal_code,
     address_line_1, address_line_2, is_primary,
     data_residency_region, jurisdiction_code, correlation_id)
VALUES
    ('ad000001-0000-4000-8000-000000000001', 'aa000001-0000-4000-8000-000000000001',
     'BILLING', 'US', 'California', 'San Francisco', '94105',
     '1 Market Street', 'Suite 300', TRUE, 'us-east-1', 'US-CA', 'seed-corr-addr-1'),
    ('ad000002-0000-4000-8000-000000000002', 'aa000002-0000-4000-8000-000000000002',
     'BUSINESS', 'US', 'New York', 'New York', '10010',
     '200 Park Avenue', NULL, TRUE, 'us-east-1', 'US-NY', 'seed-corr-addr-2')
ON CONFLICT (address_id) DO NOTHING;

-- ── 6. Customer relationship (enterprise parent ──▶ retail employee) ──────────
INSERT INTO customer.customer_relationships
    (relationship_id, source_customer_id, target_customer_id, relationship_type,
     correlation_id, evidence_id)
VALUES (
    'ce000001-0000-4000-8000-000000000001',
    'cc000002-0000-4000-8000-000000000002',  -- enterprise (source)
    'cc000001-0000-4000-8000-000000000001',  -- retail (target)
    'EMPLOYEE', 'seed-corr-rel-1', 'seed-evidence-rel-1')
ON CONFLICT (source_customer_id, target_customer_id, relationship_type) DO NOTHING;

-- ── 7. Customer preferences (Class C) ─────────────────────────────────────────
INSERT INTO customer.customer_preferences
    (preference_id, customer_id, preference_key, preference_value)
VALUES
    ('cf000001-0000-4000-8000-000000000001', 'cc000001-0000-4000-8000-000000000001',
     'communication_channel', 'EMAIL'),
    ('cf000002-0000-4000-8000-000000000002', 'cc000001-0000-4000-8000-000000000001',
     'invoice_format', 'PDF'),
    ('cf000003-0000-4000-8000-000000000003', 'cc000002-0000-4000-8000-000000000002',
     'communication_channel', 'EMAIL')
ON CONFLICT (customer_id, preference_key) DO UPDATE SET preference_value = EXCLUDED.preference_value;

-- ── 8. Outbox events (ZN-ADR-010 transactional outbox) ────────────────────────
-- A couple of PROCESSED domain events so a downstream consumer / outbox poller
-- has realistic history to read.
INSERT INTO customer.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status,
     schema_version, tenant_id, brand_id, processed_at)
VALUES (
    'ce0b0001-0000-4000-8000-000000000001',
    'Customer', 'cc000001-0000-4000-8000-000000000001',
    'customer.activated.v1',
    '{"customer_id":"cc000001-0000-4000-8000-000000000001","lifecycle_status":"ACTIVE"}'::jsonb,
    'PROCESSED', 'v1',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    CURRENT_TIMESTAMP)
ON CONFLICT (id) DO NOTHING;

INSERT INTO customer.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status,
     schema_version, tenant_id, brand_id)
VALUES (
    'ce0b0002-0000-4000-8000-000000000002',
    'Account', 'ac000001-0000-4000-8000-000000000001',
    'account.opened.v1',
    '{"account_id":"ac000001-0000-4000-8000-000000000001","account_number":"ACC-1001"}'::jsonb,
    'PENDING', 'v1',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c')
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification summary (psql only) ──────────────────────────────────────────
\echo 'Seed applied. Row counts:'
SELECT 'parties'         AS entity, count(*) FROM customer.parties                 WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'customers',      count(*) FROM customer.customers                WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'accounts',       count(*) FROM customer.accounts                 WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'contact_methods',count(*) FROM customer.contact_methods          WHERE party_id IN ('aa000001-0000-4000-8000-000000000001','aa000002-0000-4000-8000-000000000002')
UNION ALL SELECT 'addresses',      count(*) FROM customer.addresses                WHERE party_id IN ('aa000001-0000-4000-8000-000000000001','aa000002-0000-4000-8000-000000000002')
UNION ALL SELECT 'relationships',  count(*) FROM customer.customer_relationships   WHERE source_customer_id = 'cc000002-0000-4000-8000-000000000002'
UNION ALL SELECT 'preferences',    count(*) FROM customer.customer_preferences     WHERE customer_id IN ('cc000001-0000-4000-8000-000000000001','cc000002-0000-4000-8000-000000000002')
UNION ALL SELECT 'outbox',         count(*) FROM customer.outbox                   WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
