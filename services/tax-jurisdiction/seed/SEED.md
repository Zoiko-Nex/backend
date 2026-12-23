# tax-jurisdiction — Seed Data & Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Seeds an active US-CA jurisdiction policy, a draft GB-LON policy, a customer tax
exemption, and one recorded tax decision for the Acme tenant — aligned with the
identity-tenancy seed.

> **Auth model.** Verifies RS256 JWTs from identity-tenancy via its JWKS;
> tenant/brand from the verified claims (never a header). `/health` is public.
> Start with `IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`.
>
> **Engine role (P1-7).** Billing never hardcodes tax. It asks this service,
> which resolves the active jurisdiction policy, applies exemptions, computes the
> tax, and records an immutable (Class A) decision returned by `tax_decision_id`.
>
> **Exact money (ZN-ADR-011).** Amounts are integer minor units; rates are basis
> points (1 bps = 0.01%). Tax = taxable × Σ component bps / 10000, HALF_UP.

---

## 1. How to apply

```bash
cd services/tax-jurisdiction
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=tax_schema_migrations" up
go run ./seed
```

Run end-to-end:
```bash
( cd ../identity-tenancy && go run ./cmd/server & )                            # :8080
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &   # :8089
bash ./scripts/smoke_test.sh
```

---

## 2. Connection & auth

| | |
|---|---|
| REST base URL (dev) | `http://localhost:8089` |
| Token issuer | identity-tenancy `http://localhost:8080` |
| Auth | `Authorization: Bearer <token>` (every route except `/health`) |
| Tenant | bound to the JWT — no `X-Tenant-Id` header |

Resolves tenant `1a2b3c4d-…`, brand `9f8e7d6c-…`.

---

## 3. Seeded data

### Jurisdiction policies (Class B)

| Policy | ID | Jurisdiction | Provider | Status |
|---|---|---|---|---|
| US-CA telecom | `7a000001-0000-4000-8000-000000000001` | `US-CA` (USD) | `LOCAL_TABLE` | `ACTIVE` |
| GB-LON VAT | `7a000002-0000-4000-8000-000000000002` | `GB-LON` (GBP) | `SURETAX` | `DRAFT` |

`provider_name`: `SURETAX`, `CERETAX` (external — fall back to the cached rate
table when not integrated, flagging `is_fallback`), `LOCAL_TABLE`, `MANUAL`,
`INTERNAL` (compute directly). State machine: `DRAFT → ACTIVE → SUPERSEDED`.

US-CA `tax_category_map`:
- `TELECOM_USAGE` → FEDERAL_EXCISE 3.00% + CA_STATE_TELECOM 7.25%
- `DEVICE_SALE` → CA_SALES_TAX 7.25%
- `DEFAULT` → CA_GENERAL 5.00% (used when a category is not explicitly mapped)

### Tax exemption (Class B)

| Exemption | ID | Customer | Jurisdiction | Category | Status |
|---|---|---|---|---|---|
| Gov entity | `e8000001-0000-4000-8000-000000000001` | `c0570001-…` | `US-CA` | `TELECOM_USAGE` | `ACTIVE` |

Determining tax for that customer + US-CA + TELECOM_USAGE returns a zero-rated
decision tied to the certificate. State machine: `ACTIVE → REVOKED / EXPIRED`.

### Tax decision (Class A — append-only)

| Decision | ID | Taxable | Tax | Jurisdiction |
|---|---|---|---|---|
| Invoice telecom | `dec00001-0000-4000-8000-000000000001` | `10000` ($100.00) | `1025` ($10.25) | `US-CA` |

Decisions are **never edited** — a correction is a new decision.

---

## 4. Endpoint reference

All require `Authorization: Bearer <token>`.

### Jurisdiction policies
`POST /v1/jurisdiction-policies` `{jurisdiction_code, country_code, provider_name, policy_version, currency_code, tax_category_map}` ·
`GET /v1/jurisdiction-policies` `?jurisdiction_code=&status=` · `/active?jurisdiction_code=` · `/{id}` · `PUT /{id}` ·
`POST /{id}/activate` `/{id}/supersede`

### Tax decisions (engine)
`POST /v1/tax-decisions` `{aggregate_type, aggregate_id, jurisdiction_code, tax_category, taxable_amount_minor_units, currency_code, customer_id?, usage_type?}` ·
`GET /v1/tax-decisions` `?jurisdiction_code=` or `?aggregate_type=&aggregate_id=` · `/dashboard` · `/{id}`

### Tax exemptions
`POST /v1/tax-exemptions` `{customer_id, jurisdiction_code, certificate_ref, tax_category?, exemption_reason?, valid_to?}` ·
`GET /v1/tax-exemptions` `?customer_id=&status=` · `/{id}` · `POST /{id}/revoke`

---

## 5. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```
`UNAUTHORIZED` (401), `INVALID_INPUT` (400), `NOT_FOUND` (404),
`STATE_CONFLICT` (409), `CONCURRENCY_CONFLICT` (409, retryable),
`UNPROCESSABLE` (422 — currency mismatch / category not mapped),
`INTERNAL_ERROR` (500, retryable).

---

## 6. ⚠️ Production note

Dev/test data only. Real jurisdiction policies are authored and approved through
a governed workflow; tax decisions are produced by the engine in response to
Billing/rating requests. External providers (SureTax/CereTax) must be wired to
live integrations — until then, determinations against external-provider
policies are flagged `is_fallback` for revenue-assurance review.
