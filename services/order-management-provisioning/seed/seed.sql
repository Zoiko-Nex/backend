-- ─────────────────────────────────────────────────────────────────────────────
-- order-management-provisioning — Production-shaped seed data
--
-- Populates ONE tenant ("Acme Telecom") aligned with the identity-tenancy seed,
-- so an identity-tenancy JWT resolves to this data. After the gateway strips the
-- ten_/brnd_ prefixes the token resolves to:
--     tenant_id = 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d
--     brand_id  = 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- The order graph references the SAME customer/account/product IDs used by the
-- customer-account and product-catalogue seeds, so the cross-service story is
-- consistent:
--     customer_id = cc000001-0000-4000-8000-000000000001  (retail, ACTIVE)
--     account_id  = ac000001-0000-4000-8000-000000000001  (retail account)
--     product_id  = b0000001-0000-4000-8000-000000000001  (prepaid 5GB)
--
-- Seeds the Order → OrderItem → Provisioning → SIM chain at several lifecycle
-- stages, plus outbox events. Fixed UUIDs (see SEED.md).
--
-- ZN-ADR-011 exact money: order_items.amount_minor_units is integer minor units.
-- Idempotent: safe to re-run.
--
-- Apply with:  psql "$POSTGRES_DSN" -f seed/seed.sql   or   go run ./seed
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── 1. Orders ─────────────────────────────────────────────────────────────────
-- 1a. ACTIVE new-service order (fully provisioned happy path).
INSERT INTO ordering.orders
    (order_id, tenant_id, brand_id, customer_id, account_id, subscriber_id,
     order_type, status, catalog_version_id, policy_version_id,
     jurisdiction_code, country_code, currency_code, correlation_id, workflow_id)
VALUES (
    'd0000001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'cc000001-0000-4000-8000-000000000001', 'ac000001-0000-4000-8000-000000000001',
    'e5b00001-0000-4000-8000-000000000001',
    'NEW_SERVICE', 'ACTIVE', 'CATALOG-2026-Q2', 'POLICY-2026-01',
    'US-CA', 'US', 'USD', 'seed-corr-order-1', 'order-saga-seed00000001')
ON CONFLICT (order_id) DO UPDATE SET status = EXCLUDED.status;

-- 1b. PENDING order (exercise the lifecycle: VALIDATE → CONFIRM → PROVISION → ACTIVATE).
INSERT INTO ordering.orders
    (order_id, tenant_id, brand_id, customer_id, account_id, subscriber_id,
     order_type, status, catalog_version_id, policy_version_id,
     jurisdiction_code, country_code, currency_code, correlation_id, workflow_id)
VALUES (
    'd0000002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'cc000001-0000-4000-8000-000000000001', 'ac000001-0000-4000-8000-000000000001',
    'e5b00002-0000-4000-8000-000000000002',
    'ADD_ON', 'PENDING', 'CATALOG-2026-Q2', 'POLICY-2026-01',
    'US-CA', 'US', 'USD', 'seed-corr-order-2', 'order-saga-seed00000002')
ON CONFLICT (order_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 2. Order Items (exact money) ───────────────────────────────────────────────
INSERT INTO ordering.order_items
    (order_item_id, order_id, tenant_id, product_id, offer_id, catalog_version_id,
     quantity, amount_minor_units, currency_code, status, correlation_id)
VALUES
    ('17e30001-0000-4000-8000-000000000001', 'd0000001-0000-4000-8000-000000000001', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     'b0000001-0000-4000-8000-000000000001', '0ffe0001-0000-4000-8000-000000000001',
     'CATALOG-2026-Q2', 1, 2000, 'USD', 'ACTIVE', 'seed-corr-item-1'),
    ('17e30002-0000-4000-8000-000000000002', 'd0000002-0000-4000-8000-000000000002', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     'b0000001-0000-4000-8000-000000000001', NULL,
     'CATALOG-2026-Q2', 2, 4000, 'USD', 'PENDING', 'seed-corr-item-2')
ON CONFLICT (order_item_id) DO NOTHING;

-- ── 3. Provisioning Records ────────────────────────────────────────────────────
-- 3a. ACTIVATED provisioning for the active order.
INSERT INTO ordering.provisioning_records
    (provisioning_id, order_id, tenant_id, brand_id, customer_id, account_id, subscriber_id,
     product_id, network_identity, service_type, status, provider_ref,
     jurisdiction_code, correlation_id)
VALUES (
    'b9000001-0000-4000-8000-000000000001',
    'd0000001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'cc000001-0000-4000-8000-000000000001', 'ac000001-0000-4000-8000-000000000001',
    'e5b00001-0000-4000-8000-000000000001',
    'b0000001-0000-4000-8000-000000000001', '310150123456789', 'MOBILE_DATA',
    'ACTIVATED', 'RSP-REF-0001', 'US-CA', 'seed-corr-prov-1')
ON CONFLICT (provisioning_id) DO UPDATE SET status = EXCLUDED.status;

-- 3b. PENDING provisioning for the pending order.
INSERT INTO ordering.provisioning_records
    (provisioning_id, order_id, tenant_id, brand_id, customer_id, account_id, subscriber_id,
     product_id, network_identity, service_type, status,
     jurisdiction_code, correlation_id)
VALUES (
    'b9000002-0000-4000-8000-000000000002',
    'd0000002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    'cc000001-0000-4000-8000-000000000001', 'ac000001-0000-4000-8000-000000000001',
    'e5b00002-0000-4000-8000-000000000002',
    'b0000001-0000-4000-8000-000000000001', '', 'MOBILE_DATA',
    'PENDING', 'US-CA', 'seed-corr-prov-2')
ON CONFLICT (provisioning_id) DO UPDATE SET status = EXCLUDED.status;

-- ── 4. SIM Records ─────────────────────────────────────────────────────────────
-- 4a. ACTIVATED physical SIM bound to the active order/customer.
INSERT INTO ordering.sim_records
    (sim_id, tenant_id, brand_id, iccid, eid, imsi, msisdn, sim_type, status,
     assigned_customer_id, assigned_account_id, assigned_subscriber_id,
     provisioning_id, order_id, jurisdiction_code, correlation_id)
VALUES (
    '5111d001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    '8901260123456789012', '', '310150123456789', '+14155550199', 'PHYSICAL', 'ACTIVATED',
    'cc000001-0000-4000-8000-000000000001', 'ac000001-0000-4000-8000-000000000001',
    'e5b00001-0000-4000-8000-000000000001',
    'b9000001-0000-4000-8000-000000000001', 'd0000001-0000-4000-8000-000000000001',
    'US-CA', 'seed-corr-sim-1')
ON CONFLICT (tenant_id, iccid) DO UPDATE SET status = EXCLUDED.status;

-- 4b. INVENTORY eSIM (unassigned — exercise ASSIGN → ACTIVATE).
INSERT INTO ordering.sim_records
    (sim_id, tenant_id, brand_id, iccid, eid, sim_type, status,
     jurisdiction_code, correlation_id)
VALUES (
    '5111d002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
    '8901260123456789099', '89033023425100000000000000000001', 'ESIM', 'INVENTORY',
    'US-CA', 'seed-corr-sim-2')
ON CONFLICT (tenant_id, iccid) DO UPDATE SET status = EXCLUDED.status;

-- ── 5. Outbox events (ZN-ADR-010) ──────────────────────────────────────────────
INSERT INTO ordering.outbox
    (outbox_id, aggregate_id, aggregate_type, event_type, payload_json, status)
VALUES (
    'c0b00001-0000-4000-8000-000000000001',
    'd0000001-0000-4000-8000-000000000001', 'Order',
    'ordering.order.activated.v1',
    '{"order_id":"d0000001-0000-4000-8000-000000000001","status":"ACTIVE"}'::jsonb,
    'PROCESSED')
ON CONFLICT (outbox_id) DO NOTHING;

INSERT INTO ordering.outbox
    (outbox_id, aggregate_id, aggregate_type, event_type, payload_json, status)
VALUES (
    'c0b00002-0000-4000-8000-000000000002',
    'b9000001-0000-4000-8000-000000000001', 'ProvisioningRecord',
    'provisioning.record.activated.v1',
    '{"provisioning_id":"b9000001-0000-4000-8000-000000000001","status":"ACTIVATED"}'::jsonb,
    'PENDING')
ON CONFLICT (outbox_id) DO NOTHING;

COMMIT;

-- ── Verification summary (psql only) ──────────────────────────────────────────
\echo 'Seed applied. Row counts:'
SELECT 'orders'       AS entity, count(*) FROM ordering.orders               WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'order_items',  count(*) FROM ordering.order_items          WHERE order_id IN ('d0000001-0000-4000-8000-000000000001','d0000002-0000-4000-8000-000000000002')
UNION ALL SELECT 'provisioning', count(*) FROM ordering.provisioning_records WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'sims',         count(*) FROM ordering.sim_records          WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'outbox',       count(*) FROM ordering.outbox;
