-- Domain 16: AI & Decision Intelligence Seed Data
-- Standard: Class B Operational Truth

INSERT INTO ai.recommendations (
    id, tenant_id, brand_id, target_aggregate_type, target_aggregate_id,
    recommended_action, status, confidence_score, model_version_id,
    explanation, risk_category, human_approval_required, evidence_id,
    correlation_id, created_at
) VALUES (
    '550e8400-e29b-41d4-a716-446655440000', 
    'tnt_default_001', 
    'brnd_main', 
    'Customer', 
    '770e8400-e29b-41d4-a716-446655440111', 
    'SUSPEND_FOR_FRAUD', 
    'DRAFTED', 
    0.9850, 
    'fraud-detector-v1.2', 
    'Detected high-frequency calls to high-risk international prefixes.', 
    'CRITICAL', 
    true, 
    'ev_seed_001',
    '330e8400-e29b-41d4-a716-446655440000',
    NOW()
);
