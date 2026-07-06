-- ─────────────────────────────────────────────────────────────────────────────
-- fraud-risk — Production-shaped seed data
--
-- One tenant ("Acme Telecom") aligned with the identity-tenancy seed:
--     tenant_id = 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d
--     brand_id  = 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- Seeds three fraud cases at different lifecycle stages, a risk signal,
-- and an active fraud rule. Fixed UUIDs (see SEED.md).
--
-- AI guardrail: recommended_action is a suggestion only — no direct action.
-- Idempotent: safe to re-run.
--
-- Apply with:  psql "$POSTGRES_DSN" -f seed/seed.sql   or   go run ./seed
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── 1. Fraud cases ────────────────────────────────────────────────────────────

-- OPEN — high-risk SIM-swap alert, not yet assigned
INSERT INTO fraud.cases
    (fraud_case_id, tenant_id, brand_id, country_code, jurisdiction_code,
     case_type, status, risk_score, risk_level, priority,
     description, recommended_action, correlation_id)
VALUES (
    'fc110001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'US', 'US-CA',
    'SIM_SWAP_FRAUD', 'OPEN', 88, 'HIGH', 'P1',
    'Subscriber reported SIM swap they did not initiate. Three consecutive failed PIN attempts followed by successful port-out request from different IP.',
    'Suspend outbound porting and notify subscriber via registered email.',
    'seed-corr-fc-1')
ON CONFLICT (fraud_case_id) DO UPDATE SET status = EXCLUDED.status;

-- INVESTIGATING — payment fraud being reviewed
INSERT INTO fraud.cases
    (fraud_case_id, tenant_id, brand_id, country_code, jurisdiction_code,
     case_type, status, risk_score, risk_level, priority,
     description, assigned_to, correlation_id)
VALUES (
    'fc110002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'US', 'US-CA',
    'PAYMENT_FRAUD', 'INVESTIGATING', 72, 'HIGH', 'P2',
    'Three declined card attempts from different cards within 10 minutes, followed by successful payment from a previously unseen card.',
    'fraud-team@acme.com',
    'seed-corr-fc-2')
ON CONFLICT (fraud_case_id) DO UPDATE SET status = EXCLUDED.status;

-- RESOLVED — usage abuse, closed as confirmed fraud
INSERT INTO fraud.cases
    (fraud_case_id, tenant_id, brand_id, country_code, jurisdiction_code,
     case_type, status, risk_score, risk_level, priority,
     description, resolution_notes, resolved_at, correlation_id)
VALUES (
    'fc110003-0000-4000-8000-000000000003',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'US', 'US-CA',
    'USAGE_ABUSE', 'RESOLVED', 95, 'CRITICAL', 'P1',
    '40 GB data consumed in 2 hours via roaming — consistent with device resale fraud.',
    'Subscriber account suspended. IMEI blacklisted. SIM deactivated. Case referred to legal.',
    NOW() - INTERVAL '3 days',
    'seed-corr-fc-3')
ON CONFLICT (fraud_case_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 2. Risk signal (AI model — linked to the OPEN SIM-swap case) ──────────────
INSERT INTO fraud.risk_signals
    (signal_id, fraud_case_id, tenant_id,
     signal_source, signal_type, signal_score,
     model_id, model_version, model_confidence, model_explanation,
     raw_signal, correlation_id)
VALUES (
    'd5110001-0000-4000-8000-000000000001',
    'fc110001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
    'AI_MODEL', 'SIM_SWAP_ALERT', 91,
    'fraud-scorer-v2', '2.1.0', 0.9130, 'High velocity PIN failures followed by port-out from new device fingerprint — pattern matches confirmed SIM-swap fraud cluster.',
    '{"event":"port_out_request","ip":"203.0.113.55","device_fingerprint":"fp_new_9a2c","pin_failures":3,"time_window_seconds":180}'::jsonb,
    'seed-corr-sig-1')
ON CONFLICT (signal_id) DO NOTHING;

-- ── 3. Fraud rule (ACTIVE velocity rule) ──────────────────────────────────────
INSERT INTO fraud.fraud_rules
    (rule_id, tenant_id, brand_id,
     name, description, rule_type, status,
     config_json, output_score, output_type)
VALUES (
    'fa110001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'PIN Failure Velocity', 'Flags accounts with 3+ failed PIN attempts within 5 minutes.',
    'VELOCITY', 'ACTIVE',
    '{"event_type":"PIN_FAILURE","max_count":3,"window_seconds":300}'::jsonb,
    75, 'RISK_SCORE')
ON CONFLICT (rule_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 4. Outbox event (for the OPEN case — pending relay) ───────────────────────
INSERT INTO fraud.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json,
     status, tenant_id, brand_id)
VALUES (
    'c0ba0003-0000-4000-8000-000000000001',
    'FraudCase', 'fc110001-0000-4000-8000-000000000001',
    'fraud.case.opened.v1',
    '{"case_type":"SIM_SWAP_FRAUD","risk_level":"HIGH","risk_score":88}'::jsonb,
    'PENDING',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c')
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification (psql only) ───────────────────────────────────────────────────
\echo 'Seed applied. Row counts:'
SELECT 'fraud_cases'   AS entity, count(*) FROM fraud.cases        WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'risk_signals', count(*) FROM fraud.risk_signals  WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'fraud_rules',  count(*) FROM fraud.fraud_rules   WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'outbox',       count(*) FROM fraud.outbox        WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
