# evidence-ledger — Seed Data Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Seeds five evidence records across three aggregate types for one tenant (Acme Telecom),
giving the frontend and integration tests a real, deterministic chain to query and verify.

All IDs below are **fixed** and safe to hard-code in dev/test config.

---

## 1. How to apply the seed

```bash
# 1. Run migrations first
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=evidence_schema_migrations" up

# 2. Start the service (dev mode — identity-tenancy not required)
POSTGRES_DSN="postgresql://postgres:zoikonex_dev_secret@localhost:5432/zoikonex?sslmode=disable" \
  go run ./cmd/server &

# 3. Run the seeder with a JWT from identity-tenancy (POST /oauth/v1/token)
TOKEN=<jwt> go run ./seed
```

The seeder reads the JWT from `TOKEN` (it needs `evidence:write` or tenant admin), then calls `POST /v1/evidence` five
times. It prints the `evidence_id` returned for each record.

---

## 2. Base URLs, headers & auth

| | |
|---|---|
| **REST base URL (dev)** | `http://localhost:8093` |
| **gRPC addr** | `:50056` (internal only) |
| **Auth header** | `Authorization: Bearer <token>` |
| **Correlation (optional)** | `X-Correlation-ID: <uuid>` |

**Tenant is NOT a header.** It is extracted from JWT claims. Get the token
from identity-tenancy (`POST /oauth/v1/token`); this service does not mint tokens.

---

## 3. Seeded records

Five records are seeded in order. Sequence numbers depend on the DB state at seed
time; use `GET /v1/evidence?aggregate_type=X&aggregate_id=Y` to look them up.

| # | Aggregate Type | Aggregate ID | Producer Service | Action in payload |
|---|---|---|---|---|
| 1 | `Invoice` | `30000000-0000-0000-0001-000000000001` | `billing-invoice` | `INVOICE_CREATED` |
| 2 | `Payment` | `30000000-0000-0000-0002-000000000001` | `payments` | `PAYMENT_CAPTURED` |
| 3 | `KYCApplication` | `30000000-0000-0000-0003-000000000001` | `custmr-lfc-kyc` | `KYC_APPROVED` |
| 4 | `RegulatoryExport` | `30000000-0000-0000-0004-000000000001` | `reporting-regulatory` | `EXPORT_GENERATED` |
| 5 | `RatedCharge` | `30000000-0000-0000-0005-000000000001` | `usage-ingestion` | `CHARGE_RATED` |

Tenant: `10000000-0000-0000-0000-000000000001` (Acme Telecom)
Brand:  `20000000-0000-0000-0000-000000000001`

---

## 4. Verifying the chain

After seeding, verify each record and the full range:

```bash
# Get the evidence_id for the Invoice record
EV_ID=$(curl -s -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8093/v1/evidence?aggregate_type=Invoice&aggregate_id=30000000-0000-0000-0001-000000000001" \
  | jq -r '.items[0].EvidenceID')

# Verify single record (expect valid: true)
curl -s -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8093/v1/evidence/$EV_ID/verify" | jq .

# Verify a range of chain sequences (e.g., 1 to 5)
curl -s -H "Authorization: Bearer $TOKEN" \
  "http://localhost:8093/v1/evidence/verify-range?from=1&to=5" | jq .
```

A healthy chain returns:

```json
{
  "valid": true,
  "items": [
    { "evidence_id": "...", "chain_sequence": 1, "valid": true, "hash_valid": true, "chain_valid": true, "signature_valid": true }
  ]
}
```

---

## 5. Smoke test

```bash
bash ./scripts/smoke_test.sh
# Expected: PASS: 18   FAIL: 0
```

The smoke test appends its own records, verifies them, and checks all error paths —
it does not depend on the seed records.
