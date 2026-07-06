# product-catalogue-commercial — Frontend API Integration Guide

The commercial brain of ZoikoNex: products, offers and price rules. Everything
downstream (orders, rating, billing, tax) references a **catalog version** owned
here. For seeded data and per-endpoint bodies see [`seed/SEED.md`](seed/SEED.md).

Three invariants the UI must respect:
- **Auth via identity-tenancy.** No login here; send a Bearer JWT from
  identity-tenancy. Tenant/brand come from the token, never a header.
- **Exact money (ZN-ADR-011).** Prices are integer minor units + currency code,
  never floats. `2000` + `USD` = `$20.00`.
- **Catalog versioning.** Every product/offer/price rule carries
  `catalog_version_id`. Downstream domains rate against the version active at the
  event time — yesterday's usage rates against yesterday's catalog.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8082` |
| Token issuer | identity-tenancy `http://localhost:8080` |
| gRPC `:50053` | Internal service-to-service only — not for the browser. |

## 2. Configuration

Backend environment variables (see `.env.example` for the authoritative,
copy-pasteable template). Not needed by frontend code, but useful for standing
up a local backend to point the UI at.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `GRPC_ADDR` | No | `:50053` | Internal gRPC address (product/offer/price-rule servers) |
| `HTTP_ADDR` | No | `:8082` | Public REST gateway address |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list for the HTTP gateway |
| `POSTGRES_DSN` | **Yes** | *(none — fails closed)* | Catalogue DB connection string; must use `sslmode=require`/`verify-full` unless `ALLOW_INSECURE_DB=true` |
| `ALLOW_INSECURE_DB` | No | `false` | Local-dev-only escape hatch to permit `sslmode=disable` in `POSTGRES_DSN` |
| `IDENTITY_JWKS_URL` | No | *(empty)* | identity-tenancy JWKS endpoint used to verify RS256 JWTs; empty falls back to a dev key (requires `ALLOW_DEV_JWT=true`) |
| `ALLOW_DEV_JWT` | No | `false` | Must be `true` to allow the self-signed dev JWT fallback; boot fails otherwise if `IDENTITY_JWKS_URL` is empty (prevents auth-bypass) |
| `JWT_EXPECTED_ISSUER` | No | *(empty — skip check)* | Optional `iss` claim validation on incoming JWTs |
| `JWT_EXPECTED_AUDIENCE` | No | *(empty — skip check)* | Optional `aud` claim validation on incoming JWTs |
| `KAFKA_BROKERS` | No | *(empty)* | Comma-separated broker list for the transactional outbox relay; empty disables Kafka publishing and its health check |

## 3. Auth — federated

This service verifies RS256 JWTs against identity-tenancy's JWKS
(`IDENTITY_JWKS_URL` on the backend). Mint a dev token:

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → Bearer against :8082
```

Token lifetime 15 min; tenant is bound to the token. **No `X-Tenant-ID` header.**

## 4. Exact money

```js
const dollars = priceRule.amount_minor_units / 100;        // 2000 → 20.00
body.amount_minor_units = Math.round(20.00 * 100);         // 2000
body.currency_code = "USD";
```
Do not assume 2 decimals for every currency — use the ISO 4217 exponent.

## 5. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "details": {}, "correlation_id": "…", "retryable": false }
```
Branch on `code`, show `message`, log `correlation_id`, retry only when `retryable`.

| HTTP | code | Meaning |
|---|---|---|
| 400 | `INVALID_INPUT` | Bad/missing field or malformed JSON |
| 401 | `UNAUTHORIZED` | Token missing/expired/invalid |
| 404 | `NOT_FOUND` | Resource doesn't exist |
| 422 | `INVALID_INPUT` | Illegal lifecycle transition for current state |
| 500 | `INTERNAL_ERROR` | Transient (`retryable:true`) |

## 6. Endpoint matrix

See [`seed/SEED.md`](seed/SEED.md) §4 for the full table, bodies and enum values.
Summary: products (POST/GET-list/GET/PATCH), offers (POST/GET/PATCH +
`/v1/products/{id}/offers`), price-rules (POST/GET/PATCH +
`/v1/products/{id}/price-rules`).

### State machines (why you get 422)
- **Product:** `DRAFT → REVIEW → ACTIVE → SUSPENDED → RETIRED`. `SUBMIT_FOR_REVIEW`
  from DRAFT; `ACTIVATE` from DRAFT/REVIEW; `SUSPEND` from ACTIVE; `RETIRE` from
  ACTIVE/SUSPENDED.
- **Offer:** `DRAFT → ACTIVE → EXPIRED → RETIRED`. `ACTIVATE` only from DRAFT.
- **Price rule:** Class A. Once `immutable_after_status` is reached, monetary
  fields can't be edited — create a new price rule with a new `effective_from`.

## 7. Gotchas

1. **No `X-Tenant-ID` header** — tenant is bound to the JWT.
2. **Need identity-tenancy running** for any call — its JWKS verifies your token.
   Tokens die on its restart; re-mint.
3. **Money is integer minor units** — never send a decimal price.
4. **Catalog version is mandatory commercially** — set `catalog_version_id` on
   creates so downstream rating is reproducible.
5. **404 returns `code: NOT_FOUND`**; invalid lifecycle action returns 422.

## 8. Smoke-test

```bash
cd services/product-catalogue-commercial
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh        # expect: ✔ All N endpoint checks passed.
```
