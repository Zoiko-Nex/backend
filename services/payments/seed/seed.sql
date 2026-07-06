-- ─────────────────────────────────────────────────────────────────────────────
-- payments — Production-shaped seed data
--
-- One tenant ("Acme Telecom") aligned with the identity-tenancy seed:
--     tenant_id = 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d
--     brand_id  = 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- Seeds, so list/get endpoints return data on a fresh DB:
--   • a CAPTURED card payment intent (refundable / settleable)
--   • an AUTHORISED card payment intent (capturable / voidable)
--   • a CREATED mobile-money intent (async rail; webhook-confirmable)
--   • the payment_events trail for the captured intent
--   • one PENDING outbox event
--
-- PCI: only tokenised references (payment_method_token). No raw card data.
-- ZN-ADR-011 exact money: all amounts are integer minor units.
-- Idempotent: safe to re-run.
--
-- Apply with:  psql "$POSTGRES_DSN" -f seed/seed.sql   or   go run ./seed
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── 1. CAPTURED card payment — $100.00 USD against invoice ────────────────────
INSERT INTO payments.payment_intents
    (payment_intent_id, tenant_id, brand_id, jurisdiction_code,
     invoice_id, account_id, customer_id,
     payment_rail, provider_name, status,
     amount_minor_units, currency_code,
     payment_method_token, provider_payment_id, idempotency_key,
     immutable_after_status, evidence_id,
     authorised_at, captured_at,
     correlation_id, version)
VALUES (
    'ea100001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US-CA',
    'a9900001-0000-4000-8000-000000000001',
    'acc00001-0000-4000-8000-000000000001', 'c0570001-0000-4000-8000-000000000001',
    'CARD', 'STRIPE', 'CAPTURED',
    10000, 'USD',
    'pm_seed_visa_4242', 'sim_ea1000010000', 'seed-idem-pay-1',
    'CAPTURED', 'ev_sim_seed_0001',
    NOW() - INTERVAL '2 hours', NOW() - INTERVAL '2 hours',
    'seed-corr-pay-1', 3)
ON CONFLICT (payment_intent_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 2. AUTHORISED card payment — $42.50 USD (capturable) ──────────────────────
INSERT INTO payments.payment_intents
    (payment_intent_id, tenant_id, brand_id,
     account_id, customer_id,
     payment_rail, provider_name, status,
     amount_minor_units, currency_code,
     payment_method_token, provider_payment_id, idempotency_key,
     immutable_after_status, authorised_at, correlation_id, version)
VALUES (
    'ea100002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'acc00001-0000-4000-8000-000000000001', 'c0570001-0000-4000-8000-000000000001',
    'CARD', 'STRIPE', 'AUTHORISED',
    4250, 'USD',
    'pm_seed_mc_5555', 'sim_ea1000020000', 'seed-idem-pay-2',
    'CAPTURED', NOW() - INTERVAL '30 minutes', 'seed-corr-pay-2', 2)
ON CONFLICT (payment_intent_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 3. CREATED mobile-money intent — async rail (webhook confirms) ────────────
INSERT INTO payments.payment_intents
    (payment_intent_id, tenant_id, brand_id,
     account_id, customer_id,
     payment_rail, provider_name, status,
     amount_minor_units, currency_code,
     provider_payment_id, idempotency_key,
     immutable_after_status, correlation_id, version)
VALUES (
    'ea100003-0000-4000-8000-000000000003',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'acc00002-0000-4000-8000-000000000002', 'c0570002-0000-4000-8000-000000000002',
    'MOBILE_MONEY', 'MTN_MOMO', 'CREATED',
    25000, 'USD',
    'sim_pay000030000', 'seed-idem-pay-3',
    'CAPTURED', 'seed-corr-pay-3', 2)
ON CONFLICT (payment_intent_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 4. payment_events trail for the captured intent ───────────────────────────
INSERT INTO payments.payment_events
    (event_id, payment_intent_id, tenant_id, event_type, from_status, to_status,
     provider_event_id, event_amount_minor_units, currency_code, evidence_id, correlation_id)
VALUES
    ('eb000001-0000-4000-8000-000000000001', 'ea100001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', 'AUTHORISATION', 'CREATED', 'AUTHORISED',
     'sim_ea1000010000', 10000, 'USD', NULL, 'seed-corr-pay-1'),
    ('eb000002-0000-4000-8000-000000000002', 'ea100001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', 'CAPTURE', 'AUTHORISED', 'CAPTURED',
     'sim_ea1000010000', 10000, 'USD', 'ev_sim_seed_0001', 'seed-corr-pay-1')
ON CONFLICT (event_id) DO NOTHING;

-- ── 5. Outbox event for the captured payment ──────────────────────────────────
INSERT INTO payments.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status, tenant_id, brand_id)
VALUES (
    'c0ba0020-0000-4000-8000-000000000001',
    'payment_intent', 'ea100001-0000-4000-8000-000000000001',
    'payment.capture.succeeded.v1',
    '{"payment_intent_id":"ea100001-0000-4000-8000-000000000001","status":"CAPTURED","amount_minor_units":10000,"currency_code":"USD","provider_name":"STRIPE"}'::jsonb,
    'PENDING', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c')
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification (psql only) ───────────────────────────────────────────────────
\echo 'Seed applied. Row counts:'
SELECT 'payment_intents'    AS entity, count(*) FROM payments.payment_intents    WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'payment_events',     count(*) FROM payments.payment_events     WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'refunds',            count(*) FROM payments.refunds            WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'settlement_records', count(*) FROM payments.settlement_records WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'outbox',             count(*) FROM payments.outbox             WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
