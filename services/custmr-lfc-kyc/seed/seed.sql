-- KYC Seed Data
INSERT INTO kyc.cases (
    case_id, customer_id, tenant_id, brand_id,
    status, verification_level, risk_level, risk_score
) VALUES (
    'c0000000-0000-0000-0000-000000000001', '582d0529-d3bb-4a4e-ab7d-83c9730268d0', '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000000',
    'DRAFT', 'BASIC', 'MEDIUM', 50
) ON CONFLICT DO NOTHING;
