-- dunning-collections-disputes — seed data
-- Tenant matches the identity-tenancy admin token (ten_1a2b3c4d-…→ bare UUID).
-- All IDs are deterministic so the smoke test can reference them directly.
-- Idempotent: ON CONFLICT DO NOTHING lets the seed be re-applied safely.

BEGIN;

-- ─── Dunning Cases ────────────────────────────────────────────────────────────
INSERT INTO dunning.cases
    (dunning_case_id, tenant_id, brand_id, jurisdiction_code,
     invoice_id, customer_id, account_id,
     overdue_amount_minor_units, currency_code, status, notice_count, created_by)
VALUES
    -- A fresh PENDING case the smoke test drives through the lifecycle.
    ('dc000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'US-CA',
     'in000001-0000-4000-8000-000000000001',
     'cc000001-0000-4000-8000-000000000001',
     'ac000001-0000-4000-8000-000000000001',
     1599900, 'USD', 'PENDING', 0, 'SEED'),
    -- A case already escalated, for read/list assertions.
    ('dc000002-0000-4000-8000-000000000002',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'US-CA',
     'in000002-0000-4000-8000-000000000002',
     'cc000002-0000-4000-8000-000000000002',
     'ac000002-0000-4000-8000-000000000002',
     4200000, 'USD', 'ESCALATED', 2, 'SEED')
ON CONFLICT (dunning_case_id) DO NOTHING;

-- ─── Disputes ─────────────────────────────────────────────────────────────────
INSERT INTO dunning.disputes
    (dispute_id, tenant_id, brand_id, invoice_id, customer_id, dunning_case_id,
     dispute_reason, description, disputed_amount_minor_units, currency_code, status, created_by)
VALUES
    ('d1000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'in000002-0000-4000-8000-000000000002',
     'cc000002-0000-4000-8000-000000000002',
     'dc000002-0000-4000-8000-000000000002',
     'INCORRECT_AMOUNT', 'Customer disputes overage charges on the May cycle.',
     1200000, 'USD', 'OPEN', 'SEED')
ON CONFLICT (dispute_id) DO NOTHING;

COMMIT;

\echo '── verification (psql only) ─────────────────────────────────────────────────'
SELECT 'cases'    AS table, count(*) FROM dunning.cases    WHERE created_by = 'SEED'
UNION ALL
SELECT 'disputes' AS table, count(*) FROM dunning.disputes WHERE created_by = 'SEED';
