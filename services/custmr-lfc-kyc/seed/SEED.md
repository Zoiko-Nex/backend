# custmr-lfc-kyc — Seed Data Guide

Baseline data for verifying KYC verification flows and lifecycle audit trails.

## 1. How to apply
```bash
psql $POSTGRES_DSN -f seed/seed.sql
```

## 2. Seeded Entities

### KYC Cases
- **Case ID**: `c0000000-0000-0000-0000-000000000001`
- **Customer**: `cu990000-0000-0000-0000-000000000001`
- **Status**: `APPROVED`
- **Level**: `BASIC`

### Documents
The following document is pre-associated with the approved case:
- **Document ID**: `d0000000-0000-0000-0000-000000000001`
- **Type**: `PASSPORT`
- **Storage Ref**: `s3://zoiko-kyc/p123.jpg`
- **Status**: `VERIFIED`

## 3. Verification Steps
You can use these IDs to test "Read" access immediately after seeding:
```bash
# Fetch the seeded case
curl -H "Authorization: Bearer $TOKEN" \
  http://localhost:8091/v1/kyc/cases/c0000000-0000-0000-0000-000000000001
```
