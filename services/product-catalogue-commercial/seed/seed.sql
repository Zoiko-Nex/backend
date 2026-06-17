-- ─────────────────────────────────────────────────────────────────────────────
-- product-catalogue-commercial — Production-shaped seed data
--
-- Populates ONE tenant ("Acme Telecom") aligned with the identity-tenancy seed,
-- so a JWT minted by identity-tenancy carries a tenant_id this data is scoped to.
-- After the gateway strips the ten_/brnd_ display prefixes the token resolves to:
--     tenant_id = 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d
--     brand_id  = 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- Seeds the commercial catalog: products (prepaid ONLINE + postpaid OFFLINE +
-- enterprise pooled), offers, and Class A price rules (exact money, integer minor
-- units), plus a couple of outbox events. Every row uses a FIXED UUID for
-- deterministic frontend/test reference (see SEED.md).
--
-- ZN-ADR-011 (Exact money): price_rules.amount_minor_units is integer minor units.
-- Catalog version rule (Ecosystem Guide §8.1): every row carries catalog_version_id.
--
-- Idempotent: safe to re-run.
--
-- Apply with:  psql "$POSTGRES_DSN" -f seed/seed.sql
--        or:   go run ./seed
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── 1. Products (Class B — state-machine controlled) ──────────────────────────
-- 1a. Prepaid data bundle — ONLINE charging, ACTIVE.
INSERT INTO catalogue.products
    (product_id, tenant_id, brand_id, country_code, jurisdiction_code,
     product_name, product_type, charging_model, charge_structure, currency_code,
     tax_category, status, catalog_version_id, policy_version_id,
     data_residency_region, source_system, correlation_id, created_by)
VALUES (
    'b0000001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'US', 'US-CA',
    'Acme Prepaid 5GB Data Bundle', 'PREPAID', 'ONLINE', 'ONE_TIME', 'USD',
    'TELECOM_DATA', 'ACTIVE', 'CATALOG-2026-Q2', 'POLICY-2026-01',
    'us-east-1', 'seed', 'seed-corr-prod-1', 'seed')
ON CONFLICT (product_id) DO UPDATE SET status = EXCLUDED.status;

-- 1b. Postpaid monthly plan — OFFLINE charging, recurring, ACTIVE.
INSERT INTO catalogue.products
    (product_id, tenant_id, brand_id, country_code, jurisdiction_code,
     product_name, product_type, charging_model, charge_structure, currency_code,
     tax_category, status, catalog_version_id, policy_version_id,
     data_residency_region, source_system, correlation_id, created_by)
VALUES (
    'b0000002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'US', 'US-CA',
    'Acme Postpaid Unlimited', 'POSTPAID', 'OFFLINE', 'RECURRING', 'USD',
    'TELECOM_VOICE_DATA', 'ACTIVE', 'CATALOG-2026-Q2', 'POLICY-2026-01',
    'us-east-1', 'seed', 'seed-corr-prod-2', 'seed')
ON CONFLICT (product_id) DO UPDATE SET status = EXCLUDED.status;

-- 1c. Enterprise pooled plan — OFFLINE, pooled, DRAFT (exercise lifecycle).
INSERT INTO catalogue.products
    (product_id, tenant_id, brand_id, country_code, jurisdiction_code,
     product_name, product_type, charging_model, charge_structure, currency_code,
     tax_category, status, catalog_version_id, policy_version_id,
     data_residency_region, source_system, correlation_id, created_by)
VALUES (
    'b0000003-0000-4000-8000-000000000003',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'US', 'US-NY',
    'Acme Enterprise Pooled 1TB', 'WHOLESALE', 'OFFLINE', 'POOLED', 'USD',
    'TELECOM_DATA', 'DRAFT', 'CATALOG-2026-Q2', 'POLICY-2026-01',
    'us-east-1', 'seed', 'seed-corr-prod-3', 'seed')
ON CONFLICT (product_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 2. Offers (Class B) ───────────────────────────────────────────────────────
INSERT INTO catalogue.offers
    (offer_id, product_id, tenant_id, brand_id, country_code, jurisdiction_code,
     offer_name, description, eligibility_rules, discount_rules, contract_rules,
     validity_days, status, catalog_version_id, policy_version_id,
     data_residency_region, source_system, correlation_id, created_by)
VALUES
    ('0ffe0001-0000-4000-8000-000000000001', 'b0000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US', 'US-CA',
     'Prepaid 5GB Launch Offer', 'Intro pricing for new prepaid subscribers',
     '{"new_customers_only":true}', '{"intro_discount_pct":20}', '{"min_term_days":0}',
     30, 'ACTIVE', 'CATALOG-2026-Q2', 'POLICY-2026-01',
     'us-east-1', 'seed', 'seed-corr-offer-1', 'seed'),
    ('0ffe0002-0000-4000-8000-000000000002', 'b0000002-0000-4000-8000-000000000002',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US', 'US-CA',
     'Postpaid Unlimited 12-Month', 'Annual contract for unlimited plan',
     '{"credit_check":true}', '{"loyalty_discount_pct":10}', '{"min_term_days":365}',
     365, 'ACTIVE', 'CATALOG-2026-Q2', 'POLICY-2026-01',
     'us-east-1', 'seed', 'seed-corr-offer-2', 'seed')
ON CONFLICT (offer_id) DO NOTHING;

-- ── 3. Price Rules (Class A — financial truth, exact money) ───────────────────
-- 3a. Prepaid 5GB = $20.00 USD one-time.
INSERT INTO catalogue.price_rules
    (price_rule_id, product_id, offer_id, tenant_id, brand_id, country_code, jurisdiction_code,
     amount_minor_units, currency_code, rounding_policy_id, charge_structure, billing_period,
     catalog_version_id, policy_version_id, data_residency_region,
     source_system, correlation_id, created_by, immutable_after_status,
     net_amount_minor_units, tax_amount_minor_units, gross_amount_minor_units)
VALUES (
    'a0000001-0000-4000-8000-000000000001',
    'b0000001-0000-4000-8000-000000000001', '0ffe0001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US', 'US-CA',
    2000, 'USD', 'ROUND-HALF-UP-2DP', 'ONE_TIME', 'ONE_TIME',
    'CATALOG-2026-Q2', 'POLICY-2026-01', 'us-east-1',
    'seed', 'seed-corr-price-1', 'seed', 'ACTIVE',
    2000, 0, 2000)
ON CONFLICT (price_rule_id) DO NOTHING;

-- 3b. Postpaid Unlimited = $65.00 USD / month.
INSERT INTO catalogue.price_rules
    (price_rule_id, product_id, offer_id, tenant_id, brand_id, country_code, jurisdiction_code,
     amount_minor_units, currency_code, rounding_policy_id, charge_structure, billing_period,
     catalog_version_id, policy_version_id, data_residency_region,
     source_system, correlation_id, created_by, immutable_after_status,
     net_amount_minor_units, tax_amount_minor_units, gross_amount_minor_units)
VALUES (
    'a0000002-0000-4000-8000-000000000002',
    'b0000002-0000-4000-8000-000000000002', '0ffe0002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US', 'US-CA',
    6500, 'USD', 'ROUND-HALF-UP-2DP', 'RECURRING', 'MONTHLY',
    'CATALOG-2026-Q2', 'POLICY-2026-01', 'us-east-1',
    'seed', 'seed-corr-price-2', 'seed', 'ACTIVE',
    6500, 0, 6500)
ON CONFLICT (price_rule_id) DO NOTHING;

-- 3c. Enterprise pooled 1TB = £4,000.00 GBP / month (multi-currency demo, no offer).
INSERT INTO catalogue.price_rules
    (price_rule_id, product_id, offer_id, tenant_id, brand_id, country_code, jurisdiction_code,
     amount_minor_units, currency_code, rounding_policy_id, charge_structure, billing_period,
     catalog_version_id, policy_version_id, data_residency_region,
     source_system, correlation_id, created_by, immutable_after_status,
     net_amount_minor_units, tax_amount_minor_units, gross_amount_minor_units)
VALUES (
    'a0000003-0000-4000-8000-000000000003',
    'b0000003-0000-4000-8000-000000000003', NULL,
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'GB', 'GB-ENG',
    400000, 'GBP', 'ROUND-HALF-UP-2DP', 'POOLED', 'MONTHLY',
    'CATALOG-2026-Q2', 'POLICY-2026-01', 'us-east-1',
    'seed', 'seed-corr-price-3', 'seed', 'ACTIVE',
    400000, 0, 400000)
ON CONFLICT (price_rule_id) DO NOTHING;

-- ── 4. Outbox events (ZN-ADR-010) ─────────────────────────────────────────────
INSERT INTO catalogue.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status,
     schema_version, tenant_id, brand_id, processed_at)
VALUES (
    'c0b00001-0000-4000-8000-000000000001',
    'Product', 'b0000001-0000-4000-8000-000000000001',
    'product.activated.v1',
    '{"product_id":"b0000001-0000-4000-8000-000000000001","status":"ACTIVE"}'::jsonb,
    'PROCESSED', 'v1',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    CURRENT_TIMESTAMP)
ON CONFLICT (id) DO NOTHING;

INSERT INTO catalogue.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status,
     schema_version, tenant_id, brand_id)
VALUES (
    'c0b00002-0000-4000-8000-000000000002',
    'PriceRule', 'a0000002-0000-4000-8000-000000000002',
    'pricerule.created.v1',
    '{"price_rule_id":"a0000002-0000-4000-8000-000000000002","amount_minor_units":6500,"currency_code":"USD"}'::jsonb,
    'PENDING', 'v1',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c')
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification summary (psql only) ──────────────────────────────────────────
\echo 'Seed applied. Row counts:'
SELECT 'products'    AS entity, count(*) FROM catalogue.products    WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'offers',      count(*) FROM catalogue.offers      WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'price_rules', count(*) FROM catalogue.price_rules WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'outbox',      count(*) FROM catalogue.outbox      WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
