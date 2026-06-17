-- ─────────────────────────────────────────────────────────────────────────────
-- tax-jurisdiction — Production-shaped seed data
--
-- One tenant ("Acme Telecom") aligned with the identity-tenancy seed:
--     tenant_id = 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d
--     brand_id  = 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- Seeds:
--   • an ACTIVE US-CA jurisdiction policy (LOCAL_TABLE provider; computes live)
--   • a DRAFT GB-LON policy (SURETAX provider; activate to exercise the flow)
--   • an ACTIVE tax exemption for a customer in US-CA
--   • one recorded tax decision (so list/get endpoints return data)
--
-- ZN-ADR-011 exact money: all amounts are integer minor units; rates in bps.
-- Idempotent: safe to re-run.
--
-- Apply with:  psql "$POSTGRES_DSN" -f seed/seed.sql   or   go run ./seed
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── 1. ACTIVE jurisdiction policy — US-CA (computes locally, no fallback) ─────
INSERT INTO tax.jurisdiction_policies
    (policy_id, tenant_id, brand_id, jurisdiction_code, country_code,
     provider_name, policy_version, tax_category_map, currency_code,
     invoice_language_code, invoice_locale_code, rounding_policy_id,
     reporting_duty, status, correlation_id)
VALUES (
    '7a000001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'US-CA', 'US',
    'LOCAL_TABLE', '2026.06-CA-v1',
    '{
       "TELECOM_USAGE": {"components": [
           {"name": "FEDERAL_EXCISE",   "rate_bps": 300},
           {"name": "CA_STATE_TELECOM", "rate_bps": 725}
       ]},
       "DEVICE_SALE":   {"components": [{"name": "CA_SALES_TAX", "rate_bps": 725}]},
       "DEFAULT":       {"components": [{"name": "CA_GENERAL",   "rate_bps": 500}]}
     }'::jsonb,
    'USD', 'en', 'en-US', 'HALF_UP',
    '{"regime": "US_TELECOM", "filing": "QUARTERLY"}'::jsonb,
    'ACTIVE', 'seed-corr-pol-1')
ON CONFLICT (policy_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 2. DRAFT jurisdiction policy — GB-LON (external provider; activate later) ─
INSERT INTO tax.jurisdiction_policies
    (policy_id, tenant_id, brand_id, jurisdiction_code, country_code,
     provider_name, policy_version, tax_category_map, currency_code,
     invoice_language_code, invoice_locale_code, rounding_policy_id, status, correlation_id)
VALUES (
    '7a000002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'GB-LON', 'GB',
    'SURETAX', '2026.06-GB-v1',
    '{"TELECOM_USAGE": {"components": [{"name": "UK_VAT", "rate_bps": 2000}]},
      "DEFAULT":       {"components": [{"name": "UK_VAT", "rate_bps": 2000}]}}'::jsonb,
    'GBP', 'en', 'en-GB', 'HALF_UP', 'DRAFT', 'seed-corr-pol-2')
ON CONFLICT (policy_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 3. ACTIVE exemption — customer zero-rated for US-CA TELECOM_USAGE ─────────
INSERT INTO tax.exemptions
    (exemption_id, tenant_id, brand_id, customer_id, jurisdiction_code, tax_category,
     certificate_ref, exemption_reason, status, correlation_id)
VALUES (
    'e8000001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'c0570001-0000-4000-8000-000000000001', 'US-CA', 'TELECOM_USAGE',
    'CA-EXEMPT-2026-0001', 'Government entity — telecom services exempt.',
    'ACTIVE', 'seed-corr-exm-1')
ON CONFLICT (exemption_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 4. Recorded tax decision (Class A) — $100.00 telecom usage in US-CA ───────
-- taxable 10000 minor; 3% federal (300) + 7.25% state (725) = 1025 minor tax.
INSERT INTO tax.decisions
    (tax_decision_id, tenant_id, brand_id, jurisdiction_code, country_code,
     aggregate_type, aggregate_id, tax_category, usage_type,
     provider_name, policy_version_id, provider_request_id, provider_raw_response,
     taxable_amount_minor_units, tax_amount_minor_units, currency_code, rounding_policy_id,
     tax_breakdown, is_fallback, immutable_after_status, correlation_id)
VALUES (
    'dec00001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'US-CA', 'US',
    'Invoice', 'a9900001-0000-4000-8000-000000000001', 'TELECOM_USAGE', 'DATA',
    'LOCAL_TABLE', '2026.06-CA-v1', 'dec00001-0000-4000-8000-000000000001',
    '{"provider":"LOCAL_TABLE","computed_locally":true}'::jsonb,
    10000, 1025, 'USD', 'HALF_UP',
    '[{"name":"FEDERAL_EXCISE","rate_bps":300,"amount_minor_units":300},
      {"name":"CA_STATE_TELECOM","rate_bps":725,"amount_minor_units":725}]'::jsonb,
    FALSE, 'RECORDED', 'seed-corr-dec-1')
ON CONFLICT (tax_decision_id) DO NOTHING;

-- ── 5. Outbox event for the recorded decision ─────────────────────────────────
INSERT INTO tax.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status, tenant_id, brand_id)
VALUES (
    'c0ba0010-0000-4000-8000-000000000001',
    'tax_decision', 'dec00001-0000-4000-8000-000000000001',
    'tax.decision.recorded.v1',
    '{"tax_decision_id":"dec00001-0000-4000-8000-000000000001","tax_amount_minor_units":1025,"currency_code":"USD","jurisdiction_code":"US-CA"}'::jsonb,
    'PENDING', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c')
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification (psql only) ───────────────────────────────────────────────────
\echo 'Seed applied. Row counts:'
SELECT 'jurisdiction_policies' AS entity, count(*) FROM tax.jurisdiction_policies WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'decisions',  count(*) FROM tax.decisions   WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'exemptions', count(*) FROM tax.exemptions  WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'outbox',     count(*) FROM tax.outbox      WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
