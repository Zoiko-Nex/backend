-- ─────────────────────────────────────────────────────────────────────────────
-- revenue-assurance — Production-shaped seed data
--
-- One tenant ("Acme Telecom") aligned with the identity-tenancy seed. After the
-- gateway strips ten_/brnd_:
--     tenant_id = 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d
--     brand_id  = 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- Seeds a reconciliation run, a leakage case detected by it, and an assurance
-- rule. Fixed UUIDs (see SEED.md).
--
-- ZN-ADR-011 exact money: leakage_amount_minor_units is integer minor units.
-- Idempotent: safe to re-run.
--
-- Apply with:  psql "$POSTGRES_DSN" -f seed/seed.sql   or   go run ./seed
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── 1. Reconciliation run (COMPLETED full-chain run for May) ──────────────────
INSERT INTO assurance.reconciliation_runs
    (run_id, tenant_id, brand_id, country_code, jurisdiction_code,
     run_type, period_start, period_end, status,
     records_checked, records_matched, records_mismatched, records_missing,
     leakage_cases_opened, correlation_id)
VALUES (
    'aa110001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US', 'US-CA',
    'FULL_CHAIN', '2026-05-01T00:00:00Z', '2026-05-31T23:59:59Z', 'COMPLETED',
    100000, 99850, 120, 30, 1, 'seed-corr-run-1')
ON CONFLICT (run_id) DO UPDATE SET status = EXCLUDED.status;

-- A second run still RUNNING (exercise complete/fail/partial lifecycle).
INSERT INTO assurance.reconciliation_runs
    (run_id, tenant_id, brand_id, country_code, jurisdiction_code,
     run_type, period_start, period_end, status, correlation_id)
VALUES (
    'aa110002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US', 'US-CA',
    'RATING_TO_BILLING', '2026-06-01T00:00:00Z', '2026-06-30T23:59:59Z', 'RUNNING', 'seed-corr-run-2')
ON CONFLICT (run_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 2. Leakage case (OPEN, detected by the completed run) ─────────────────────
INSERT INTO assurance.leakage_cases
    (leakage_case_id, tenant_id, brand_id, country_code, jurisdiction_code,
     run_id, leakage_type, severity, status, description,
     leakage_amount_minor_units, currency_code, correlation_id)
VALUES (
    '1eac0001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US', 'US-CA',
    'aa110001-0000-4000-8000-000000000001',
    'UNRATED_USAGE', 'HIGH', 'OPEN',
    '30 usage records ingested but never rated in the May full-chain reconciliation.',
    45000, 'USD', 'seed-corr-leak-1')
ON CONFLICT (leakage_case_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 3. Assurance rule (ACTIVE completeness rule) ──────────────────────────────
INSERT INTO assurance.assurance_rules
    (rule_id, tenant_id, brand_id, name, rule_type, status,
     config_json, applicable_run_type, description)
VALUES (
    'a4110001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'Usage-to-Rating Completeness', 'COMPLETENESS', 'ACTIVE',
    '{"max_unrated_pct":0.1,"window_minutes":1440}'::jsonb, 'USAGE_TO_RATING',
    'Flags usage records not rated within 24h as potential leakage.')
ON CONFLICT (rule_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 4. Outbox event ────────────────────────────────────────────────────────────
INSERT INTO assurance.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status, tenant_id, brand_id)
VALUES (
    'c0ba0001-0000-4000-8000-000000000001',
    'LeakageCase', '1eac0001-0000-4000-8000-000000000001',
    'assurance.leakage_case.opened.v1',
    '{"leakage_type":"UNRATED_USAGE","severity":"HIGH","leakage_amount_minor_units":45000,"currency_code":"USD"}'::jsonb,
    'PENDING', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c')
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification (psql only) ───────────────────────────────────────────────────
\echo 'Seed applied. Row counts:'
SELECT 'reconciliation_runs' AS entity, count(*) FROM assurance.reconciliation_runs WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'leakage_cases', count(*) FROM assurance.leakage_cases             WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'assurance_rules', count(*) FROM assurance.assurance_rules         WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'outbox', count(*) FROM assurance.outbox                           WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
