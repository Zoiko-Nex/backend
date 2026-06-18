-- Seed data for Rating & Charging
-- NOTE: all IDs in UUID columns must be valid UUIDs (UUID type enforced by Postgres)

-- Test subscriber 1: moderate prepaid balance
INSERT INTO rating.balance_accounts (
    balance_account_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
    subscriber_id, account_id, customer_id, product_id,
    balance_minor_units, reserved_minor_units, currency_code,
    status, version, created_at, updated_at
) VALUES (
    'ba000000-0000-0000-0000-000000000001',
    '00000000-0000-0000-0000-000000000001',
    '00000000-0000-0000-0000-000000000001',
    'us-east-1', 'US',
    '77700000-0000-0000-0000-000000000001',  -- subscriber_id
    'ac700000-0000-0000-0000-000000000001',  -- account_id
    'cu700000-0000-0000-0000-000000000001',  -- customer_id
    'pr700000-0000-0000-0000-000000000001',  -- product_id (basic voice)
    500000, 0, 'USD',
    'ACTIVE', 1, NOW(), NOW()
) ON CONFLICT (balance_account_id) DO NOTHING;

-- Test subscriber 2: larger prepaid balance for data plan
INSERT INTO rating.balance_accounts (
    balance_account_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
    subscriber_id, account_id, customer_id, product_id,
    balance_minor_units, reserved_minor_units, currency_code,
    status, version, created_at, updated_at
) VALUES (
    'ba000000-0000-0000-0000-000000000002',
    '00000000-0000-0000-0000-000000000001',
    '00000000-0000-0000-0000-000000000001',
    'us-east-1', 'US',
    '88800000-0000-0000-0000-000000000001',  -- subscriber_id
    'ac800000-0000-0000-0000-000000000001',  -- account_id
    'cu800000-0000-0000-0000-000000000001',  -- customer_id
    'pr800000-0000-0000-0000-000000000001',  -- product_id (unlimited data)
    1000000, 0, 'USD',
    'ACTIVE', 1, NOW(), NOW()
) ON CONFLICT (balance_account_id) DO NOTHING;
