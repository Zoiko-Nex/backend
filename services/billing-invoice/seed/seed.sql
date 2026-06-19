-- ─────────────────────────────────────────────────────────────────────────────
-- billing-invoice — deterministic seed
--
-- Seeds one fully-formed tenant (Acme Telecom) with bill cycles, an ISSUED
-- invoice (with line items and a credit note), a DRAFT invoice, and outbox
-- events. All IDs are FIXED so the frontend and smoke tests can hard-code them.
--
-- Tenant/brand match the identity-tenancy admin token; account/customer IDs
-- match the customer-account seed, so the billing view lines up with the
-- customer's master record.
--
--   tenant_id : 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d  (Acme Telecom)
--   brand_id  : 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--   account   : ac000001-0000-4000-8000-000000000001  (retail, from customer-account)
--   customer  : cc000001-0000-4000-8000-000000000001
--
-- Money is integer minor units (ZN-ADR-011): 55000 = $550.00 USD.
-- Idempotent: every INSERT is ON CONFLICT DO NOTHING, safe to re-run.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── Bill cycles ───────────────────────────────────────────────────────────────
INSERT INTO billing.bill_cycles
    (bill_cycle_id, tenant_id, brand_id, account_id, customer_id, cycle_type,
     cycle_start_at, cycle_end_at, status, version)
VALUES
    ('bc000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'ac000001-0000-4000-8000-000000000001', 'cc000001-0000-4000-8000-000000000001',
     'MONTHLY', NOW() - INTERVAL '60 days', NOW() - INTERVAL '30 days', 'INVOICED', 1),
    ('bc000002-0000-4000-8000-000000000002',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'ac000001-0000-4000-8000-000000000001', 'cc000001-0000-4000-8000-000000000001',
     'MONTHLY', NOW() - INTERVAL '30 days', NOW(), 'OPEN', 1)
ON CONFLICT (bill_cycle_id) DO NOTHING;

-- ── Invoices ──────────────────────────────────────────────────────────────────
-- in000001: ISSUED (immutable) — happy-path reads, credit/debit notes attach here.
-- in000002: DRAFT — add line items / issue / cancel against this one.
INSERT INTO billing.invoices
    (invoice_id, tenant_id, brand_id, bill_cycle_id, account_id, customer_id,
     invoice_number, status, subtotal_minor_units, tax_amount_minor_units, total_minor_units,
     currency_code, issue_date, due_date, issued_at, evidence_id, created_by, updated_by, version)
VALUES
    ('in000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'bc000001-0000-4000-8000-000000000001',
     'ac000001-0000-4000-8000-000000000001', 'cc000001-0000-4000-8000-000000000001',
     'INV-2026-0001', 'ISSUED', 50000, 5000, 55000,
     'USD', (NOW() - INTERVAL '30 days')::date, (NOW())::date, NOW() - INTERVAL '30 days',
     'ev000001-0000-4000-8000-000000000001', 'system', 'system', 3),
    ('in000002-0000-4000-8000-000000000002',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'bc000002-0000-4000-8000-000000000002',
     'ac000001-0000-4000-8000-000000000001', 'cc000001-0000-4000-8000-000000000001',
     'INV-2026-0002', 'DRAFT', 0, 0, 0,
     'USD', NULL, (NOW() + INTERVAL '30 days')::date, NULL, NULL, 'system', 'system', 1)
ON CONFLICT (invoice_id) DO NOTHING;

-- ── Line items for the issued invoice ─────────────────────────────────────────
INSERT INTO billing.invoice_line_items
    (line_item_id, invoice_id, tenant_id, line_description, usage_type, quantity, quantity_unit,
     unit_amount_minor_units, line_amount_minor_units, tax_amount_minor_units, total_amount_minor_units,
     currency_code, sort_order)
VALUES
    ('li000001-0000-4000-8000-000000000001',
     'in000001-0000-4000-8000-000000000001', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     'Monthly plan — Unlimited 5G', 'RECURRING', 1, 'MONTH',
     40000, 40000, 4000, 44000, 'USD', 1),
    ('li000002-0000-4000-8000-000000000002',
     'in000001-0000-4000-8000-000000000001', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     'International roaming — data', 'USAGE', 2, 'GB',
     5000, 10000, 1000, 11000, 'USD', 2)
ON CONFLICT (line_item_id) DO NOTHING;

-- ── Credit note against the issued invoice (over-billing correction) ──────────
INSERT INTO billing.credit_notes
    (credit_note_id, tenant_id, brand_id, invoice_id, credit_note_number, reason_code,
     reason_description, amount_minor_units, tax_credit_minor_units, total_credit_minor_units,
     currency_code, status, version)
VALUES
    ('cn000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'in000001-0000-4000-8000-000000000001', 'CN-2026-0001', 'BILLING_ERROR',
     'Roaming charge applied in error', 5000, 500, 5500, 'USD', 'ISSUED', 1)
ON CONFLICT (credit_note_id) DO NOTHING;

-- ── Outbox (ADR-010 transactional outbox) ─────────────────────────────────────
INSERT INTO billing.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status, tenant_id, brand_id, processed_at)
VALUES
    ('0b000001-0000-4000-8000-000000000001',
     'Invoice', 'in000001-0000-4000-8000-000000000001', 'billing.invoice.issued.v1',
     '{"invoice_id":"in000001-0000-4000-8000-000000000001","invoice_number":"INV-2026-0001","total_minor_units":55000,"currency_code":"USD","status":"ISSUED"}'::jsonb,
     'PROCESSED', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', NOW() - INTERVAL '30 days'),
    ('0b000002-0000-4000-8000-000000000002',
     'CreditNote', 'cn000001-0000-4000-8000-000000000001', 'billing.credit_note.issued.v1',
     '{"note_id":"cn000001-0000-4000-8000-000000000001","invoice_id":"in000001-0000-4000-8000-000000000001","total_minor_units":5500,"currency_code":"USD","reason_code":"BILLING_ERROR"}'::jsonb,
     'PENDING', '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c', NULL)
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification (psql only — the Go seed runner stops reading at the first \echo)
\echo ''
\echo '✔ billing-invoice seed applied. Row counts for tenant 1a2b3c4d-…:'
SELECT 'bill_cycles' AS entity, count(*) FROM billing.bill_cycles WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL
SELECT 'invoices',    count(*) FROM billing.invoices    WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL
SELECT 'line_items',  count(*) FROM billing.invoice_line_items WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL
SELECT 'credit_notes', count(*) FROM billing.credit_notes WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL
SELECT 'outbox',      count(*) FROM billing.outbox      WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
