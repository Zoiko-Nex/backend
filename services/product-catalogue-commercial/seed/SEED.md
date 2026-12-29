# product-catalogue-commercial — Seed Data & Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Seeds the commercial catalog for one tenant ("Acme Telecom") aligned with the
identity-tenancy seed, so a JWT minted by identity-tenancy resolves to this data.
All IDs are fixed and safe to hard-code in dev/test.

> **Auth model.** This service does not issue tokens. It verifies RS256 JWTs
> minted by identity-tenancy against that service's JWKS, and reads tenant/brand
> from the verified claims (never a header). Start it with
> `IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`. See §2.

---

## 1. How to apply

```bash
cd services/product-catalogue-commercial

# Schema. On the shared dev DB use a dedicated migrations table so golang-migrate
# does not collide with the other services' version state.
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=catalogue_schema_migrations" up

# Seed (idempotent — safe to re-run)
go run ./seed                       # uses the pgx driver, no psql needed
# or: psql "$POSTGRES_DSN" -f seed/seed.sql
```

Run end-to-end:

```bash
( cd ../identity-tenancy && go run ./cmd/server & )                    # :8080
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &  # :8082
bash ./scripts/smoke_test.sh
```

---

## 2. Connection & auth

| | |
|---|---|
| REST base URL (dev) | `http://localhost:8082` |
| Token issuer | identity-tenancy `http://localhost:8080` |
| Auth header | `Authorization: Bearer <token>` (every route except `/health`) |
| Tenant | bound to the JWT — **no `X-Tenant-ID` header** |

Get a dev token:

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
```

Resolved tenant `1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d`, brand `9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c`.

---

## 3. Seeded data (tenant Acme Telecom)

### Products (Class B — state-machine controlled)
| Product | ID | Type | Charging | Status |
|---|---|---|---|---|
| Acme Prepaid 5GB Data Bundle | `b0000001-0000-4000-8000-000000000001` | `PREPAID` | `ONLINE` / one-time | `ACTIVE` |
| Acme Postpaid Unlimited | `b0000002-0000-4000-8000-000000000002` | `POSTPAID` | `OFFLINE` / recurring | `ACTIVE` |
| Acme Enterprise Pooled 1TB | `b0000003-0000-4000-8000-000000000003` | `WHOLESALE` | `OFFLINE` / pooled | `DRAFT` (for lifecycle tests) |

**Seeded products are not sellable (issue #226).** On a fresh database the
seed runs after migration `000004`, so every seeded product starts `UNMAPPED`
with `sellable: false`. (On a database seeded before `000004`, the seeded
non-ADDON/VAS products became `EXEMPT_LEGACY` and stay sellable.) Order Management refuses order items, provisioning
records and activations for them (`PRODUCT_NOT_SELLABLE`). The seed records no
carrier or billing codes and no sellability facts: codes come from the carrier
and billing systems and are never invented. To exercise a sellable product
locally, record synthetic values through the carrier mapping routes
(`PUT /v1/products/{id}/carrier-mapping`, then carrier proof, verification, a
`PASSED` end-to-end test and commercial approval). See
[API.INTEGRATION.md](../API.INTEGRATION.md#carrier-mapping-and-sellability-issue-226).
No Voice Boost product is seeded or marked sellable.

Product lifecycle: `DRAFT → REVIEW → ACTIVE → SUSPENDED → RETIRED`. Actions: `SUBMIT_FOR_REVIEW` (from DRAFT), `ACTIVATE` (from DRAFT/REVIEW), `SUSPEND` (from ACTIVE), `RETIRE` (from ACTIVE/SUSPENDED).

### Offers (Class B)
| Offer | ID | Product | Status |
|---|---|---|---|
| Prepaid 5GB Launch Offer | `0ffe0001-0000-4000-8000-000000000001` | prepaid | `ACTIVE` |
| Postpaid Unlimited 12-Month | `0ffe0002-0000-4000-8000-000000000002` | postpaid | `ACTIVE` |

Offer lifecycle: `DRAFT → ACTIVE → EXPIRED → RETIRED`. `ACTIVATE` only from DRAFT.

### Price Rules (Class A — financial truth, exact money: integer minor units)
| Price rule | ID | Product | Amount | Currency |
|---|---|---|---|---|
| Prepaid 5GB | `a0000001-0000-4000-8000-000000000001` | prepaid | `2000` = **$20.00** | USD |
| Postpaid Unlimited / mo | `a0000002-0000-4000-8000-000000000002` | postpaid | `6500` = **$65.00** | USD |
| Enterprise pooled / mo | `a0000003-0000-4000-8000-000000000003` | enterprise | `400000` = **£4,000.00** | GBP |

> ZN-ADR-011: amounts are integer minor units; divide by the currency exponent
> (100 for USD/GBP) only at display time. Price rules are Class A — corrections
> are made by a new price rule with a new `effective_from`, never an in-place edit
> once `immutable_after_status` is reached.

Every row carries `catalog_version_id = CATALOG-2026-Q2` — downstream rating/billing
must rate against the catalog version active at the event time.

---

## 4. Endpoint reference

All routes require `Authorization: Bearer <token>`.

| Method & Path | Body | Success |
|---|---|---|
| `GET /health` | – | 200 (public) |
| `POST /v1/products` | `{product_name, product_type, charging_model, charge_structure, currency_code, tax_category?, country_code?, jurisdiction_code?, catalog_version_id?, policy_version_id?}` | 201 |
| `GET /v1/products` | query `brand_id?, status?, limit?, offset?` | 200 `{products, count}` |
| `GET /v1/products/{id}` | – | 200 / 404 |
| `PATCH /v1/products/{id}` | `{action, reason?}` action ∈ `SUBMIT_FOR_REVIEW`,`ACTIVATE`,`SUSPEND`,`RETIRE` | 200 / 422 |
| `POST /v1/offers` | `{product_id, offer_name, description?, eligibility_rules?, discount_rules?, contract_rules?, validity_days?, ...}` | 201 |
| `GET /v1/offers/{id}` | – | 200 / 404 |
| `PATCH /v1/offers/{id}` | `{action, reason?}` action ∈ `ACTIVATE`,`EXPIRE`,`RETIRE` | 200 / 422 |
| `GET /v1/products/{id}/offers` | query `limit?, offset?` | 200 `{offers, count}` |
| `POST /v1/price-rules` | `{product_id, offer_id?, amount_minor_units, currency_code, rounding_policy_id?, charge_structure?, billing_period?, ...}` | 201 |
| `GET /v1/price-rules/{id}` | – | 200 / 404 |
| `PATCH /v1/price-rules/{id}` | `{amount_minor_units, currency_code, rounding_policy_id?}` | 200 / 422 |
| `GET /v1/products/{id}/price-rules` | – | 200 `{price_rules, count}` |

### Enum values
- `product_type`: `PREPAID`, `POSTPAID`, `HYBRID`, `BUNDLE`, `ADDON`, `ESIM`, `IOT`, `DEVICE_PROTECTION`, `VAS`, `WHOLESALE`, `NETWORK_API`
- `charging_model`: `ONLINE`, `OFFLINE`, `HYBRID`
- `charge_structure`: `ONE_TIME`, `RECURRING`, `USAGE_BASED`, `TIERED`, `VOLUME`, `POOLED`

---

## 5. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "details": {}, "correlation_id": "…", "retryable": false }
```
`UNAUTHORIZED` (401), `INVALID_INPUT` (400), `NOT_FOUND` (404), invalid lifecycle
transition (422), `INTERNAL_ERROR` (500, retryable).

---

## 6. ⚠️ Production note

Dev/test data only. Real catalog entries are created through the API under a
signed catalog version.
