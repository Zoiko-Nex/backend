-- ─────────────────────────────────────────────────────────────────────────────
-- partner-settlement — Production-shaped seed data
--
-- One tenant ("Acme Telecom") aligned with the identity-tenancy seed, so an
-- identity-tenancy JWT resolves here. After the gateway strips ten_/brnd_:
--     tenant_id = 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d
--     brand_id  = 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- Seeds partner cost lines (Class A, exact money), a settlement run (Class B)
-- and a dispute (Class B). Fixed UUIDs (see SEED.md).
--
-- ZN-ADR-011 exact money: *_minor_units are integer minor units, never float.
-- Class A: partner_cost_lines are append-only — corrections are reversal rows.
-- Idempotent: safe to re-run.
--
-- Apply with:  psql "$POSTGRES_DSN" -f seed/seed.sql   or   go run ./seed
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── 1. Partner Cost Lines (Class A — exact money, append-only) ────────────────
-- 1a. Carrier wholesale cost.
INSERT INTO settlement.partner_cost_lines
    (cost_line_id, tenant_id, brand_id, country_code, jurisdiction_code,
     partner_id, partner_name, settlement_type, status,
     cost_amount_minor_units, currency_code, settlement_period, correlation_id, created_by)
VALUES (
    'c0571001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US', 'US-CA',
    'a4711001-0000-4000-8000-000000000001', 'GlobalConnect Carrier',
    'CARRIER_COST', 'ACTIVE', 1250000, 'USD', '2026-05', 'seed-corr-cost-1', 'seed')
ON CONFLICT (cost_line_id) DO NOTHING;

-- 1b. Revenue share with share percentage + revenue amount.
INSERT INTO settlement.partner_cost_lines
    (cost_line_id, tenant_id, brand_id, country_code, jurisdiction_code,
     partner_id, partner_name, settlement_type, status,
     cost_amount_minor_units, revenue_amount_minor_units, share_percentage,
     currency_code, settlement_period, correlation_id, created_by)
VALUES (
    'c0571002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US', 'US-CA',
    'a4711001-0000-4000-8000-000000000001', 'GlobalConnect Carrier',
    'REVENUE_SHARE', 'ACTIVE', 300000, 1000000, 30.0000,
    'USD', '2026-05', 'seed-corr-cost-2', 'seed')
ON CONFLICT (cost_line_id) DO NOTHING;

-- 1c. ILD cost in GBP (multi-currency).
INSERT INTO settlement.partner_cost_lines
    (cost_line_id, tenant_id, brand_id, country_code, jurisdiction_code,
     partner_id, partner_name, settlement_type, status,
     cost_amount_minor_units, currency_code, settlement_period, correlation_id, created_by)
VALUES (
    'c0571003-0000-4000-8000-000000000003',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'GB', 'GB-ENG',
    'a4711002-0000-4000-8000-000000000002', 'BritTel Wholesale',
    'ILD_COST', 'ACTIVE', 87500, 'GBP', '2026-05', 'seed-corr-cost-3', 'seed')
ON CONFLICT (cost_line_id) DO NOTHING;

-- ── 2. Settlement Run (Class B — DRAFT, ready for CALCULATE→APPROVE→SETTLE) ────
INSERT INTO settlement.settlement_runs
    (run_id, tenant_id, brand_id, country_code, jurisdiction_code,
     partner_id, partner_name, status, period_start, period_end,
     total_cost_minor_units, total_revenue_minor_units, net_settlement_minor_units,
     currency_code, cost_line_count, correlation_id, created_by)
VALUES (
    '5e700001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US', 'US-CA',
    'a4711001-0000-4000-8000-000000000001', 'GlobalConnect Carrier',
    'DRAFT', '2026-05-01T00:00:00Z', '2026-05-31T23:59:59Z',
    1550000, 1000000, 550000, 'USD', 2, 'seed-corr-run-1', 'seed')
ON CONFLICT (run_id) DO UPDATE SET status = EXCLUDED.status;

-- 3. A second run already SETTLED (for read/dashboard variety) + its dispute.
INSERT INTO settlement.settlement_runs
    (run_id, tenant_id, brand_id, country_code, jurisdiction_code,
     partner_id, partner_name, status, period_start, period_end,
     total_cost_minor_units, total_revenue_minor_units, net_settlement_minor_units,
     currency_code, cost_line_count, correlation_id, created_by)
VALUES (
    '5e700002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'GB', 'GB-ENG',
    'a4711002-0000-4000-8000-000000000002', 'BritTel Wholesale',
    'DISPUTED', '2026-04-01T00:00:00Z', '2026-04-30T23:59:59Z',
    87500, 0, -87500, 'GBP', 1, 'seed-corr-run-2', 'seed')
ON CONFLICT (run_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 4. Settlement Dispute (Class B — OPEN, on the DISPUTED run) ────────────────
INSERT INTO settlement.settlement_disputes
    (dispute_id, tenant_id, brand_id, run_id, partner_id, status, reason,
     adjustment_amount_minor_units, currency_code, correlation_id, created_by)
VALUES (
    'd1570001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    '5e700002-0000-4000-8000-000000000002',
    'a4711002-0000-4000-8000-000000000002',
    'OPEN', 'Disputed ILD termination rates for April; partner statement differs by GBP 200.',
    20000, 'GBP', 'seed-corr-disp-1', 'seed')
ON CONFLICT (dispute_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 5. Outbox event ────────────────────────────────────────────────────────────
INSERT INTO settlement.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status,
     tenant_id, brand_id)
VALUES (
    'c0b50001-0000-4000-8000-000000000001',
    'PartnerCostLine', 'c0571001-0000-4000-8000-000000000001',
    'settlement.cost_line.recorded.v1',
    '{"cost_line_id":"c0571001-0000-4000-8000-000000000001","cost_amount_minor_units":1250000,"currency_code":"USD"}'::jsonb,
    'PENDING', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c')
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification (psql only) ───────────────────────────────────────────────────
\echo 'Seed applied. Row counts:'
SELECT 'cost_lines' AS entity, count(*) FROM settlement.partner_cost_lines WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'runs',       count(*) FROM settlement.settlement_runs     WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'disputes',   count(*) FROM settlement.settlement_disputes WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'outbox',     count(*) FROM settlement.outbox              WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
