-- Seed data for KYC & Lifecycle
-- Tables: kyc.cases, kyc.documents (per migration 000001_create_kyc_schema.up.sql)

-- Active KYC case for a test customer
INSERT INTO kyc.cases (
    case_id, customer_id, tenant_id, brand_id,
    status, verification_level, risk_score, risk_level,
    correlation_id, created_at, updated_at
) VALUES (
    'c0000000-0000-0000-0000-000000000001',
    'cu990000-0000-0000-0000-000000000001',  -- customer_id (UUID)
    '00000000-0000-0000-0000-000000000001',
    '00000000-0000-0000-0000-000000000001',
    'APPROVED', 'BASIC', 0, 'LOW',
    'seed-correlation-001', NOW(), NOW()
) ON CONFLICT (case_id) DO NOTHING;

-- Document for the above case
-- NOTE: storage_ref is the column name (NOT file_reference)
INSERT INTO kyc.documents (
    document_id, case_id, customer_id, tenant_id,
    document_type, storage_ref, file_size_bytes, status,
    verified_at, created_at, updated_at
) VALUES (
    'd0000000-0000-0000-0000-000000000001',
    'c0000000-0000-0000-0000-000000000001',
    'cu990000-0000-0000-0000-000000000001',
    '00000000-0000-0000-0000-000000000001',
    'PASSPORT', 's3://zoiko-kyc/p123.jpg', 0, 'VERIFIED',
    NOW(), NOW(), NOW()
) ON CONFLICT (document_id) DO NOTHING;
