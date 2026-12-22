# partner-settlement — Seed Data & Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Seeds partner cost lines, settlement runs and disputes for the Acme tenant,
aligned with the identity-tenancy seed. All IDs fixed.

> **Auth model.** Verifies RS256 JWTs minted by identity-tenancy against its JWKS;
> tenant/brand come from the verified claims (never a header). `/health` is public.
> Start with `IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`.

---

## 1. How to apply

```bash
cd services/partner-settlement

# Dedicated migrations table on the shared dev DB.
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=settlement_schema_migrations" up

go run ./seed                       # pgx runner, no psql needed
```

Run end-to-end:
```bash
( cd ../identity-tenancy && go run ./cmd/server & )                       # :8080
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &  # :8086
bash ./scripts/smoke_test.sh
```

> The smoke test mutates seeded run/dispute state on first run; re-runs return
> `409`/`422` for already-performed lifecycle actions (tolerated). Re-seed to reset.

---

## 2. Connection & auth

| | |
|---|---|
| REST base URL (dev) | `http://localhost:8086` |
| gRPC | `:50063` (proto registration pending) |
| Token issuer | identity-tenancy `http://localhost:8080` |
| Auth | `Authorization: Bearer <token>` (every route except `/health`) |
| Tenant | bound to the JWT — no `X-Tenant-Id` header |

Resolves tenant `1a2b3c4d-…`, brand `9f8e7d6c-…`.

---

## 3. Seeded data

Partners: `a4711001-…0001` (GlobalConnect Carrier, USD), `a4711002-…0002` (BritTel Wholesale, GBP).

### Partner cost lines (Class A — append-only, exact money)
| Cost line | ID | Type | Amount |
|---|---|---|---|
| Carrier cost | `c0571001-0000-4000-8000-000000000001` | `CARRIER_COST` | `1250000` = $12,500.00 USD |
| Revenue share (30%) | `c0571002-0000-4000-8000-000000000002` | `REVENUE_SHARE` | cost `300000`, revenue `1000000` USD |
| ILD cost | `c0571003-0000-4000-8000-000000000003` | `ILD_COST` | `87500` = £875.00 GBP |

Class A: cost lines are append-only — corrections are **reversal rows** via `POST /{id}/reverse`, never edits.

### Settlement runs (Class B)
| Run | ID | Status | Partner |
|---|---|---|---|
| May / GlobalConnect | `5e700001-0000-4000-8000-000000000001` | `OPEN` | USD (lifecycle: CALCULATE→SUBMIT→APPROVE→SETTLE) |
| April / BritTel | `5e700002-0000-4000-8000-000000000002` | `DISPUTED` | GBP |

Run lifecycle: `OPEN → CLOSED → STATEMENT_GENERATED → APPROVED → PAYMENT_INITIATED → SETTLED` (DISPUTED branch).

### Settlement disputes (Class B)
| Dispute | ID | Run | Status |
|---|---|---|---|
| ILD rate dispute | `d1570001-0000-4000-8000-000000000001` | `5e700002` | `OPEN` |

Dispute lifecycle: `OPEN → UNDER_INVESTIGATION → RESOLVED/REJECTED/ESCALATED`.

---

## 4. Endpoint reference

All require `Authorization: Bearer <token>`.

### Partner cost lines
| Method & Path | Notes |
|---|---|
| `POST /v1/partner-cost-lines` | `{partner_id, partner_name, settlement_type, cost_amount_minor_units, currency_code, revenue_amount_minor_units?, share_percentage?, settlement_period?}` → 201 |
| `GET /v1/partner-cost-lines` | filters: `partner_id, settlement_type, status, page_size, cursor` |
| `GET /v1/partner-cost-lines/{id}` | 200 / 404 |
| `POST /v1/partner-cost-lines/{id}/reverse` | `{reason}` → 201 reversal row · 409 if already reversed |
| `GET /v1/partner-cost-lines/sum-by-partner` | **requires** `?partner_id=&currency_code=` |
| `GET /v1/partner-cost-lines/sum-by-type` | optional `?currency_code=` |

### Settlement runs
| Method & Path | Notes |
|---|---|
| `POST /v1/settlement-runs` | `{partner_id, partner_name, currency_code, period_start, period_end}` → 201 |
| `GET /v1/settlement-runs` · `GET /v1/settlement-runs/{id}` · `GET /v1/settlement-runs/dashboard` | reads |
| `POST /v1/settlement-runs/{id}/calculate` `…/submit-for-review` `…/approve` `…/settle` `…/dispute` | lifecycle; 409/422 if illegal for current state |
| `GET /v1/settlement-runs/{id}/disputes` | disputes on a run |

### Settlement disputes
| Method & Path | Notes |
|---|---|
| `POST /v1/settlement-disputes` | `{run_id, partner_id, reason}` → 201 |
| `GET /v1/settlement-disputes` · `/{id}` · `/dashboard` | reads |
| `POST /v1/settlement-disputes/{id}/investigate` `…/resolve` `…/reject` `…/escalate` | lifecycle |

`settlement_type`: `WHOLESALE_COST`, `REVENUE_SHARE`, `COMMISSION`, `CARRIER_COST`, `ILD_COST`, `DEVICE_PROTECTION`.

---

## 5. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```
`UNAUTHORIZED` (401), `INVALID_INPUT` (400), not-found (404), conflict/illegal
transition (409 / 422), `INTERNAL_ERROR` (500, retryable).

---

## 6. ⚠️ Production note

Dev/test data only. Real cost lines arrive from rating/billing with full cost
lineage; settlement runs and disputes flow through the API + approval workflow.
