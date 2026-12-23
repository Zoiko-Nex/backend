# fraud-risk — Seed Data & Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Seeds three fraud cases at different lifecycle stages, a risk signal with AI
metadata, and an active fraud rule for the Acme tenant, aligned with the
identity-tenancy seed.

> **Auth model.** Verifies RS256 JWTs from identity-tenancy via its JWKS;
> tenant/brand from the verified claims (never a header). `/health` is public.
> Start with `IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`.
>
> **AI guardrail (ZN-ADR).** `recommended_action` is a suggestion only.
> No fraud service writes directly to Class A records (invoices, payments, KYC).

---

## 1. How to apply

```bash
cd services/fraud-risk
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=fraud_schema_migrations" up
go run ./seed
```

Run end-to-end:
```bash
( cd ../identity-tenancy && go run ./cmd/server & )                            # :8080
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &   # :8090
bash ./scripts/smoke_test.sh
```

---

## 2. Connection & auth

| | |
|---|---|
| REST base URL (dev) | `http://localhost:8090` |
| Token issuer | identity-tenancy `http://localhost:8080` |
| Auth | `Authorization: Bearer <token>` (every route except `/health`) |
| Tenant | bound to the JWT — no `X-Tenant-Id` header |

Resolves tenant `1a2b3c4d-…`, brand `9f8e7d6c-…`.

---

## 3. Seeded data

### Fraud cases (Class B)

| Case | ID | Type | Status | Risk |
|---|---|---|---|---|
| SIM-swap (unassigned) | `fc110001-0000-4000-8000-000000000001` | `SIM_SWAP_FRAUD` | `OPEN` | 88 / HIGH / P1 |
| Payment fraud (active review) | `fc110002-0000-4000-8000-000000000002` | `PAYMENT_FRAUD` | `INVESTIGATING` | 72 / HIGH / P2 |
| Usage abuse (closed) | `fc110003-0000-4000-8000-000000000003` | `USAGE_ABUSE` | `RESOLVED` | 95 / CRITICAL / P1 |

`case_type`: `USAGE_ABUSE`, `IDENTITY_FRAUD`, `PAYMENT_FRAUD`, `ROAMING_FRAUD`, `INTERNAL`, `ACCOUNT_TAKEOVER`, `SIM_SWAP_FRAUD`, `SUBSCRIPTION_FRAUD`.

State machine: `OPEN → INVESTIGATING → ESCALATED → RESOLVED / FALSE_POSITIVE → CLOSED`.

### Risk signal (Class B)

| Signal | ID | Source | Score |
|---|---|---|---|
| AI SIM-swap alert | `d5110001-0000-4000-8000-000000000001` | `AI_MODEL` (fraud-scorer-v2 / 2.1.0 / 91.3%) | 91 |

`signal_source`: `USAGE_ANOMALY`, `VELOCITY_CHECK`, `AI_MODEL`, `RULE_ENGINE`, `MANUAL`, `EXTERNAL_FEED`, `PAYMENT_PATTERN`, `SIM_SWAP_ALERT`.

AI signals must always carry `model_id`, `model_version`, `model_confidence`, and `model_explanation`.

### Fraud rule (Class B)

| Rule | ID | Type | Status |
|---|---|---|---|
| PIN Failure Velocity | `fa110001-0000-4000-8000-000000000001` | `VELOCITY` | `ACTIVE` |

`rule_type`: `VELOCITY`, `THRESHOLD`, `PATTERN`, `GEOFENCE`, `BLACKLIST`.
State machine: `DRAFT → ACTIVE → DISABLED → ARCHIVED`.

---

## 4. Endpoint reference

All require `Authorization: Bearer <token>`.

### Fraud cases
`POST /v1/fraud-cases` `{case_type, description, risk_score, customer_id?, subscriber_id?, account_id?}` ·
`GET /v1/fraud-cases` `?status=&case_type=&risk_level=&page_size=&cursor=` · `/dashboard` · `/{id}` · `/{id}/signals` ·
`POST /{id}/investigate` `/{id}/escalate` `/{id}/resolve` `/{id}/false-positive` `/{id}/close` ·
`PATCH /{id}/risk-score`

### Risk signals
`POST /v1/risk-signals` `{fraud_case_id?, signal_source, signal_type, signal_score, raw_signal, model_id?, model_version?, model_confidence?, model_explanation?}` ·
`GET /v1/risk-signals` `?page_size=&cursor=`

### Fraud rules
`POST /v1/fraud-rules` `{name, description?, rule_type, config_json, output_type, output_score?, created_by?}` ·
`GET /v1/fraud-rules` · `/active` · `/{id}` · `PUT /{id}` ·
`POST /{id}/activate` `/{id}/disable` `/{id}/archive`

---

## 5. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```
`UNAUTHORIZED` (401), `INVALID_INPUT` (400), `NOT_FOUND` (404),
`STATE_CONFLICT` (409), `CONCURRENCY_CONFLICT` (409, retryable), `INTERNAL_ERROR` (500).

---

## 6. ⚠️ Production note

Dev/test data only. Real fraud cases are opened by rule-engine evaluations,
AI model outputs and external signal feeds — never hand-written. Recommended
actions are advisory; governed workflows enact suspensions, refunds or KYC
changes.
