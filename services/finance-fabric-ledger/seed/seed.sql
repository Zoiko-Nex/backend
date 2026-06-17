-- ─────────────────────────────────────────────────────────────────────────────
-- finance-fabric-ledger — Production-shaped seed data
--
-- One tenant ("Acme Telecom") aligned with the identity-tenancy seed, so an
-- identity-tenancy JWT resolves here. After the gateway strips ten_/brnd_:
--     tenant_id = 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d
--     brand_id  = 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- Seeds Class A double-entry journal entries with balanced ledger lines
-- (debits = credits). Fixed UUIDs (see SEED.md).
--
-- ZN-ADR-011 exact money: *_minor_units are integer minor units, never float.
-- Class A: journal entries are append-only — corrections are REVERSAL entries.
-- Idempotent: safe to re-run.
--
-- Apply with:  psql "$POSTGRES_DSN" -f seed/seed.sql   or   go run ./seed
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── 1. INVOICE journal entry ($65.00 postpaid invoice: AR debit, Revenue+Tax credit) ──
INSERT INTO finance.journal_entries
    (journal_entry_id, tenant_id, brand_id, jurisdiction_code, entry_type,
     source_aggregate_type, source_aggregate_id,
     total_debit_minor_units, total_credit_minor_units, currency_code,
     description, ledger_period, correlation_id, created_by)
VALUES (
    'ce000001-0000-4000-8000-000000000001',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US-CA', 'INVOICE',
    'Invoice', 'b11c0001-0000-4000-8000-000000000001',
    6500, 6500, 'USD',
    'Postpaid Unlimited — May 2026 invoice', '2026-05', 'seed-corr-je-1', 'seed')
ON CONFLICT (journal_entry_id) DO NOTHING;

INSERT INTO finance.ledger_lines
    (ledger_line_id, journal_entry_id, tenant_id, account_code, account_name,
     debit_credit, amount_minor_units, currency_code, tax_category, description)
VALUES
    ('11d10001-0000-4000-8000-000000000001', 'ce000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '1100', 'Accounts Receivable',
     'D', 6500, 'USD', NULL, 'AR for May invoice'),
    ('11d10002-0000-4000-8000-000000000002', 'ce000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '4000', 'Service Revenue',
     'C', 6500, 'USD', 'TELECOM_VOICE_DATA', 'Recurring service revenue')
ON CONFLICT (ledger_line_id) DO NOTHING;

-- ── 2. PAYMENT journal entry (customer pays the $65.00: Cash debit, AR credit) ────
INSERT INTO finance.journal_entries
    (journal_entry_id, tenant_id, brand_id, jurisdiction_code, entry_type,
     source_aggregate_type, source_aggregate_id,
     total_debit_minor_units, total_credit_minor_units, currency_code,
     description, ledger_period, correlation_id, created_by)
VALUES (
    'ce000002-0000-4000-8000-000000000002',
    '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', 'US-CA', 'PAYMENT',
    'Payment', 'fa110001-0000-4000-8000-000000000001',
    6500, 6500, 'USD',
    'Payment received for May invoice', '2026-05', 'seed-corr-je-2', 'seed')
ON CONFLICT (journal_entry_id) DO NOTHING;

INSERT INTO finance.ledger_lines
    (ledger_line_id, journal_entry_id, tenant_id, account_code, account_name,
     debit_credit, amount_minor_units, currency_code, description)
VALUES
    ('11d10003-0000-4000-8000-000000000003', 'ce000002-0000-4000-8000-000000000002',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '1000', 'Cash',
     'D', 6500, 'USD', 'Cash received'),
    ('11d10004-0000-4000-8000-000000000004', 'ce000002-0000-4000-8000-000000000002',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '1100', 'Accounts Receivable',
     'C', 6500, 'USD', 'Clear AR on payment')
ON CONFLICT (ledger_line_id) DO NOTHING;

-- ── 3. Outbox event ────────────────────────────────────────────────────────────
INSERT INTO finance.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status, tenant_id, brand_id)
VALUES (
    'c0bf0001-0000-4000-8000-000000000001',
    'JournalEntry', 'ce000001-0000-4000-8000-000000000001',
    'finance.journal_entry.posted.v1',
    '{"journal_entry_id":"ce000001-0000-4000-8000-000000000001","entry_type":"INVOICE","total_debit_minor_units":6500,"currency_code":"USD"}'::jsonb,
    'PENDING', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c')
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification (psql only) ───────────────────────────────────────────────────
\echo 'Seed applied. Row counts:'
SELECT 'journal_entries' AS entity, count(*) FROM finance.journal_entries WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'ledger_lines', count(*) FROM finance.ledger_lines        WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL SELECT 'outbox',       count(*) FROM finance.outbox               WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
