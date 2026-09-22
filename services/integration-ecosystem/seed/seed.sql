-- ─────────────────────────────────────────────────────────────────────────────
-- integration-ecosystem — deterministic seed
--
-- Seeds one tenant (Acme Telecom) with a connector registry across provider
-- types and a few DLQ records in different states. All IDs are FIXED.
--
-- Tenant/brand match the identity-tenancy admin token so a real token resolves
-- to this data:
--   tenant_id : 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d  (Acme Telecom)
--   brand_id  : 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- Credentials are Vault PATHS only (never secrets) — AI Build Contract.
-- Idempotent: every INSERT is ON CONFLICT DO NOTHING, safe to re-run.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── Connectors ──────────────────────────────────────────────────────────────
INSERT INTO integration.connectors
    (connector_id, tenant_id, brand_id, data_residency_region, connector_name,
     connector_type, provider_name, status, auth_type, vault_credential_path,
     timeout_ms, version)
VALUES
    ('c1000000-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'us-east-1',
     'Stripe Payment Gateway', 'PAYMENT_GATEWAY', 'stripe.com', 'ACTIVE',
     'API_KEY', 'secret/integration/stripe/api-key', 5000, 1),
    ('c1000000-0000-4000-8000-000000000002',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'us-east-1',
     'M-Pesa Mobile Money', 'MOBILE_MONEY', 'safaricom.co.ke', 'ACTIVE',
     'OAUTH2_CLIENT_CREDENTIALS', 'secret/integration/mpesa/oauth', 8000, 1),
    ('c1000000-0000-4000-8000-000000000003',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'us-east-1',
     'Onfido KYC', 'KYC_VENDOR', 'onfido.com', 'DRAFT',
     'API_KEY', 'secret/integration/onfido/api-key', 5000, 1),
    ('c1000000-0000-4000-8000-000000000004',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'us-east-1',
     'Partner ILD Carrier (Tier-1)', 'ILD_CARRIER', 'partner-ild.example.com', 'SUSPENDED',
     'MTLS', 'secret/integration/ild-carrier/mtls-cert', 10000, 1),
    ('c1000000-0000-4000-8000-000000000005',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'us-east-1',
     'Nexus MVNO Platform (T-Mobile US)', 'MVNE_PLATFORM', 'nexus', 'SANDBOX',
     'JWT_PASSWORD_GRANT', 'secret/integration/nexus/jwt-pass', 8000, 1),
    ('c1000000-0000-4000-8000-000000000006',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'us-east-1',
     'DriverX Mobile — Nexus Carrier Hub', 'MVNE_PLATFORM', 'nexus', 'SANDBOX',
     'JWT_PASSWORD_GRANT', 'secret/integration/nexus-driverx/jwt-pass', 8000, 1)
ON CONFLICT (connector_id) DO NOTHING;

-- ── DLQ records ─────────────────────────────────────────────────────────────
INSERT INTO integration.dlq_records
    (dlq_id, connector_id, tenant_id, data_residency_region, event_type,
     payload_json, failure_reason, retry_count, status)
VALUES
    ('d1000000-0000-4000-8000-000000000001',
     'c1000000-0000-4000-8000-000000000001', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', 'us-east-1',
     'PaymentWebhookReceived',
     '{"payment_id":"pay_test_001","amount":5000,"currency":"USD","status":"failed"}'::jsonb,
     'downstream timeout after 3 retries', 3, 'PENDING'),
    ('d1000000-0000-4000-8000-000000000002',
     'c1000000-0000-4000-8000-000000000002', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', 'us-east-1',
     'MobileMoneyCallbackReceived',
     '{"transaction_id":"mpesa_txn_002","amount":1500,"currency":"KES","result_code":"0"}'::jsonb,
     'idempotency key collision on initial delivery', 1, 'PENDING'),
    ('d1000000-0000-4000-8000-000000000003',
     'c1000000-0000-4000-8000-000000000001', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', 'us-east-1',
     'RefundWebhookReceived',
     '{"refund_id":"re_test_003","amount":1000,"currency":"USD"}'::jsonb,
     'signature validation failed — rotated webhook secret', 0, 'WRITTEN_OFF')
ON CONFLICT (dlq_id) DO NOTHING;

COMMIT;

-- ── Verification (psql only — the Go seed runner stops reading at the first \echo)
\echo ''
\echo '✔ integration-ecosystem seed applied. Row counts for tenant 1a2b3c4d-…:'
SELECT 'connectors' AS entity, count(*) FROM integration.connectors WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL
SELECT 'dlq_records', count(*) FROM integration.dlq_records WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
