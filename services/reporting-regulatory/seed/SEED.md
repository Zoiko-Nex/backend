# reporting-regulatory — Seed Data & Testing Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

This folder seeds the database with deterministic test fixtures representing different regulatory export states. These exports can be queried, updated, and validated in development and testing.

---

## 1. How to apply the seed

To run the seeds, ensure your environment variables are configured in `.env` (configured to point to Supabase in development). Then, run:

```bash
cd services/reporting-regulatory

# 1. Run migrations if you haven't already
migrate -path migrations -database "$POSTGRES_DSN" up

# 2. Run the seed program
go run ./seed
```

You should see log output detailing the 5 seeded exports.

---

## 2. Seeded Test Records

The seed populates 5 distinct exports covering all possible states and major report types. The tenant ID used for all seeded records is:
`10000000-0000-0000-0000-000000000001` (brand `20000000-0000-0000-0000-000000000001`).

| Export ID | Status | Jurisdiction | Export Type | Period | Storage Reference |
|---|---|---|---|---|---|
| `e0000000-0000-0000-0000-000000000001` | `ACKNOWLEDGED` | `GBR` | `TELECOM_REG_REPORT` | `2026-Q1` | `gs://zoikonex-reports/GBR/2026-Q1/telecom-reg.csv.gz` |
| `e0000000-0000-0000-0000-000000000002` | `SUBMITTED` | `NGA` | `TAX_FILING` | `2026-01` | `gs://zoikonex-reports/NGA/2026-01/tax-filing.xml` |
| `e0000000-0000-0000-0000-000000000003` | `READY` | `KEN` | `KYC_REGISTER` | `2026-Q1` | `gs://zoikonex-reports/KEN/2026-Q1/kyc-register.json.gz` |
| `e0000000-0000-0000-0000-000000000004` | `GENERATING` | `GBR` | `REVENUE_REPORT` | `2026-Q1` | *None* |
| `e0000000-0000-0000-0000-000000000005` | `FAILED` | `ZAF` | `FRAUD_REPORT` | `2026-02` | *None* |

---

## 3. Running Smoke Tests

To run the local API verification checks:

```bash
# 1. Start the HTTP server
go run ./cmd/server

# 2. Run the smoke test suite (requires curl/bash)
./scripts/smoke_test.sh
```
