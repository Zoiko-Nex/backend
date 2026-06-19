<<<<<<< HEAD
-- KYC Seed Data
INSERT INTO kyc.cases (
    case_id, customer_id, tenant_id, brand_id,
    status, verification_level, risk_level, risk_score
) VALUES (
    'c0000000-0000-0000-0000-000000000001', '582d0529-d3bb-4a4e-ab7d-83c9730268d0', '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000000',
    'DRAFT', 'BASIC', 'MEDIUM', 50
) ON CONFLICT DO NOTHING;
=======
-- ─────────────────────────────────────────────────────────────────────────────
-- custmr-lfc-kyc — deterministic seed
--
-- Seeds one fully-formed tenant (Acme Telecom) with KYC cases, documents, an
-- immutable lifecycle audit trail and a couple of outbox events. All IDs are
-- FIXED so the frontend and smoke tests can hard-code them.
--
-- The tenant/brand are deliberately the SAME ones an identity-tenancy admin
-- token carries, and the customer IDs match the customer-account seed, so the
-- KYC view of a customer lines up with that customer's master record.
--
--   tenant_id : 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d  (Acme Telecom)
--   brand_id  : 9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c
--
-- Idempotent: every INSERT is ON CONFLICT DO NOTHING, safe to re-run.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ── KYC cases ─────────────────────────────────────────────────────────────────
-- ca…0001  APPROVED  — retail customer (cc…0001). Happy-path reads.
-- ca…0002  IN_REVIEW — enterprise customer (cc…0002). PATCH APPROVE/REJECT here.
-- ca…0003  DRAFT     — fresh case (cc…0003). PATCH SUBMIT → START_REVIEW here.
INSERT INTO kyc.cases
    (case_id, customer_id, tenant_id, brand_id, status, verification_level,
     risk_score, risk_level, provider_case_ref, provider_name, reviewed_by,
     reviewed_at, expires_at, created_at, updated_at)
VALUES
    ('ca000001-0000-4000-8000-000000000001',
     'cc000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'APPROVED', 'BASIC', 10, 'LOW',
     'JUMIO-REF-1001', 'Jumio', 'agent_seed_reviewer',
     NOW() - INTERVAL '30 days', NOW() + INTERVAL '335 days',
     NOW() - INTERVAL '31 days', NOW() - INTERVAL '30 days'),
    ('ca000002-0000-4000-8000-000000000002',
     'cc000002-0000-4000-8000-000000000002',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'IN_REVIEW', 'ENHANCED', 45, 'MEDIUM',
     'ONFIDO-REF-2001', 'Onfido', NULL,
     NULL, NULL,
     NOW() - INTERVAL '2 days', NOW() - INTERVAL '1 day'),
    ('ca000003-0000-4000-8000-000000000003',
     'cc000003-0000-4000-8000-000000000003',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'DRAFT', 'BASIC', 50, 'MEDIUM',
     NULL, NULL, NULL,
     NULL, NULL,
     NOW(), NOW())
ON CONFLICT (case_id) DO NOTHING;

-- ── KYC documents ─────────────────────────────────────────────────────────────
INSERT INTO kyc.documents
    (document_id, case_id, customer_id, tenant_id, document_type, document_number,
     issuing_country, storage_ref, mime_type, file_size_bytes, status,
     verified_at, created_at, updated_at)
VALUES
    ('d0000001-0000-4000-8000-000000000001',
     'ca000001-0000-4000-8000-000000000001',
     'cc000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     'PASSPORT', 'P1234567', 'GB',
     's3://kyc-docs/acme/cc0001/passport.jpg', 'image/jpeg', 245760, 'VERIFIED',
     NOW() - INTERVAL '30 days', NOW() - INTERVAL '31 days', NOW() - INTERVAL '30 days'),
    ('d0000002-0000-4000-8000-000000000002',
     'ca000001-0000-4000-8000-000000000001',
     'cc000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     'SELFIE', NULL, NULL,
     's3://kyc-docs/acme/cc0001/selfie.jpg', 'image/jpeg', 102400, 'VERIFIED',
     NOW() - INTERVAL '30 days', NOW() - INTERVAL '31 days', NOW() - INTERVAL '30 days'),
    ('d0000003-0000-4000-8000-000000000003',
     'ca000002-0000-4000-8000-000000000002',
     'cc000002-0000-4000-8000-000000000002',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     'COMPANY_REGISTRATION', 'CRN-09988776', 'GB',
     's3://kyc-docs/acme/cc0002/company-reg.pdf', 'application/pdf', 524288, 'UPLOADED',
     NULL, NOW() - INTERVAL '2 days', NOW() - INTERVAL '2 days'),
    ('d0000004-0000-4000-8000-000000000004',
     'ca000002-0000-4000-8000-000000000002',
     'cc000002-0000-4000-8000-000000000002',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     'PROOF_OF_ADDRESS', NULL, 'GB',
     's3://kyc-docs/acme/cc0002/utility-bill.pdf', 'application/pdf', 313344, 'UPLOADED',
     NULL, NOW() - INTERVAL '2 days', NOW() - INTERVAL '2 days')
ON CONFLICT (document_id) DO NOTHING;

-- ── Lifecycle events (immutable audit trail for the approved retail customer) ──
INSERT INTO kyc.lifecycle_events
    (event_id, customer_id, tenant_id, brand_id, event_type, from_status, to_status,
     actor, reason, occurred_at)
VALUES
    ('e0000001-0000-4000-8000-000000000001',
     'cc000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'CUSTOMER_CREATED', NULL, 'DRAFT', 'system', NULL, NOW() - INTERVAL '32 days'),
    ('e0000002-0000-4000-8000-000000000002',
     'cc000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'KYC_SUBMITTED', 'DRAFT', 'SUBMITTED', 'subscriber@example.com', NULL, NOW() - INTERVAL '31 days'),
    ('e0000003-0000-4000-8000-000000000003',
     'cc000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'KYC_APPROVED', 'IN_REVIEW', 'APPROVED', 'agent_seed_reviewer', NULL, NOW() - INTERVAL '30 days'),
    ('e0000004-0000-4000-8000-000000000004',
     'cc000001-0000-4000-8000-000000000001',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d',
     '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     'CUSTOMER_ACTIVATED', 'APPROVED', 'ACTIVE', 'system', NULL, NOW() - INTERVAL '30 days')
ON CONFLICT (event_id) DO NOTHING;

-- ── Outbox (ADR-010 transactional outbox) ─────────────────────────────────────
INSERT INTO kyc.outbox
    (id, aggregate_type, aggregate_id, event_type, payload_json, status,
     tenant_id, brand_id, created_at, processed_at)
VALUES
    ('0b000001-0000-4000-8000-000000000001',
     'KYCCase', 'ca000001-0000-4000-8000-000000000001', 'kyc.case.approved.v1',
     '{"case_id":"ca000001-0000-4000-8000-000000000001","customer_id":"cc000001-0000-4000-8000-000000000001","tenant_id":"1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d","brand_id":"9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c","event_type":"KYCApproved","risk_level":"LOW"}'::jsonb,
     'PROCESSED',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     NOW() - INTERVAL '30 days', NOW() - INTERVAL '30 days'),
    ('0b000002-0000-4000-8000-000000000002',
     'KYCCase', 'ca000002-0000-4000-8000-000000000002', 'kyc.case.submitted.v1',
     '{"case_id":"ca000002-0000-4000-8000-000000000002","customer_id":"cc000002-0000-4000-8000-000000000002","tenant_id":"1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d","brand_id":"9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c","event_type":"KYCCaseSubmitted"}'::jsonb,
     'PENDING',
     '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d', '9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c',
     NOW() - INTERVAL '2 days', NULL)
ON CONFLICT (id) DO NOTHING;

COMMIT;

-- ── Verification (psql only — the Go seed runner stops reading at the first \echo)
\echo ''
\echo '✔ custmr-lfc-kyc seed applied. Row counts for tenant 1a2b3c4d-…:'
SELECT 'cases'            AS entity, count(*) FROM kyc.cases            WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL
SELECT 'documents',       count(*) FROM kyc.documents       WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL
SELECT 'lifecycle_events', count(*) FROM kyc.lifecycle_events WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d'
UNION ALL
SELECT 'outbox',          count(*) FROM kyc.outbox          WHERE tenant_id = '1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d';
>>>>>>> origin/main
