# revenue-assurance — Seed Data & Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Seeds reconciliation runs, a leakage case and an assurance rule for the Acme
tenant, aligned with the identity-tenancy seed.

> **Auth model.** Verifies RS256 JWTs from identity-tenancy via its JWKS;
> tenant/brand from the verified claims (never a header). `/health` is public.
> Start with `IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`.
>
> **Scope (P1-9):** Revenue Assurance detects *leakage*; Fraud detects *abuse*.
> Separate engines. This service is read-only against other domains — it owns only
> its reconciliation results, leakage cases and rules.

---

## 1. How to apply

```bash
cd services/revenue-assurance
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=assurance_schema_migrations" up
go run ./seed
```

Run end-to-end:
```bash
( cd ../identity-tenancy && go run ./cmd/server & )                       # :8080
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &  # :8087
bash ./scripts/smoke_test.sh
```

---

## 2. Connection & auth

| | |
|---|---|
| REST base URL (dev) | `http://localhost:8087` |
| Token issuer | identity-tenancy `http://localhost:8080` |
| Auth | `Authorization: Bearer <token>` (every route except `/health`) |
| Tenant | bound to the JWT — no `X-Tenant-Id` header |

Resolves tenant `1a2b3c4d-…`, brand `9f8e7d6c-…`.

---

## 3. Seeded data

### Reconciliation runs (Class B)
| Run | ID | Type | Status |
|---|---|---|---|
| May full-chain | `aa110001-0000-4000-8000-000000000001` | `FULL_CHAIN` | `COMPLETED` (100k checked, 1 leakage) |
| June rating→billing | `aa110002-0000-4000-8000-000000000002` | `RATING_TO_BILLING` | `RUNNING` (lifecycle: complete/fail/partial) |

`run_type`: `USAGE_TO_RATING`, `RATING_TO_BILLING`, `BILLING_TO_PAYMENT`, `PAYMENT_TO_SETTLEMENT`, `FULL_CHAIN`. Status: `RUNNING → COMPLETED / FAILED / PARTIAL`.

### Leakage case (Class B)
| Case | ID | Type | Severity | Status | Amount |
|---|---|---|---|---|---|
| Unrated usage | `1eac0001-0000-4000-8000-000000000001` | `UNRATED_USAGE` | `HIGH` | `OPEN` | `45000` = $450.00 USD |

`leakage_type`: `UNRATED_USAGE`, `UNINVOICED_CHARGE`, `UNSETTLED_PAYMENT`, `TAX_DISCREPANCY`, `SETTLEMENT_GAP`, `LEDGER_MISMATCH`, `EVIDENCE_MISSING`. Status: `OPEN → UNDER_INVESTIGATION → RESOLVED / WRITTEN_OFF / FALSE_POSITIVE`. Amounts are integer minor units (ZN-ADR-011).

### Assurance rule (Class B)
| Rule | ID | Type | Status |
|---|---|---|---|
| Usage-to-Rating Completeness | `a4110001-0000-4000-8000-000000000001` | `COMPLETENESS` | `ACTIVE` |

`rule_type`: `COMPLETENESS`, `ACCURACY`, `TIMELINESS`, `THRESHOLD`, `PATTERN`. Status: `DRAFT → ACTIVE → DISABLED → ARCHIVED`.

---

## 4. Endpoint reference

All require `Authorization: Bearer <token>`.

### Reconciliation runs
`POST /v1/reconciliation-runs` `{run_type, period_start, period_end}` ·
`GET /v1/reconciliation-runs` · `/dashboard` · `/{id}` · `/{id}/leakage-cases` ·
`POST /{id}/complete` `/{id}/fail` `/{id}/partial`

### Leakage cases
`POST /v1/leakage-cases` `{run_id, leakage_type, severity, description, leakage_amount_minor_units?, currency_code?, source_aggregate_type?, source_aggregate_id?}` ·
`GET /v1/leakage-cases` · `/dashboard` · `/{id}` ·
`POST /{id}/investigate` `/{id}/resolve` `/{id}/write-off` `/{id}/false-positive`

### Assurance rules
`POST /v1/assurance-rules` `{name, rule_type, config_json, applicable_run_type?, description?}` ·
`GET /v1/assurance-rules` · `/active` · `/{id}` · `PUT /{id}` ·
`POST /{id}/activate` `/{id}/disable` `/{id}/archive`

---

## 5. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```
`UNAUTHORIZED` (401), `INVALID_INPUT` (400), not-found (404), conflict/illegal
transition (409 / 422), `INTERNAL_ERROR` (500, retryable).

---

## 6. ⚠️ Production note

Dev/test data only. Real reconciliation runs are driven by scheduled jobs reading
across usage/rating/billing/payment/settlement; leakage cases are opened by rule
evaluation, never hand-written.
