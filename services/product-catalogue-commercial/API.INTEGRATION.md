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

All routes below (except `/health`) require `Authorization: Bearer <JWT>` with
scope `catalog`; tenant/brand come from the token — never a header. For seeded
example payloads see [`seed/SEED.md`](seed/SEED.md) §4.

| Method & Path | Bearer? | Scope | Body | Success |
|---|:---:|---|---|---|
| `GET /health` | – | – | – | 200 |
| `POST /v1/products` | ✅ | `catalog` | `{product_name, product_type, charging_model?, charge_structure?, currency_code, tax_category?, country_code?, jurisdiction_code?, catalog_version_id?, policy_version_id?}` | 201 `{id, status, created_at, updated_at, product_name, product_type, charging_model, charge_structure, currency_code, tax_category, effective_from}` |
| `GET /v1/products` | ✅ | `catalog` | query `brand_id?, status?, limit?, offset?` | 200 `{products:[…ProductResponse], count}` |
| `GET /v1/products/{id}` | ✅ | `catalog` | – | 200 ProductResponse / 404 |
| `GET /v1/products/{id}/commercial-version` | ✅ | `catalog` | – | 200 `{product_id, catalog_version_id, policy_version_id, status, effective_from, effective_to}` / 404 / 422 when the product has no catalog version |
| `PATCH /v1/products/{id}` | ✅ | `catalog` | `{action: SUBMIT_FOR_REVIEW\|ACTIVATE\|SUSPEND\|RETIRE, reason?}` | 200 `{product_id, action, updated_at}` / 422 on illegal transition |
| `POST /v1/offers` | ✅ | `catalog` | `{product_id, offer_name, description?, eligibility_rules?, discount_rules?, contract_rules?, validity_days?, country_code?, jurisdiction_code?, catalog_version_id?, policy_version_id?}` | 201 `{id, status, created_at, updated_at, product_id, offer_name, description, eligibility_rules, discount_rules, contract_rules, validity_days, effective_from}` |
| `GET /v1/offers/{id}` | ✅ | `catalog` | – | 200 OfferResponse / 404 |
| `PATCH /v1/offers/{id}` | ✅ | `catalog` | `{action: ACTIVATE\|EXPIRE\|RETIRE, reason?}` | 200 `{offer_id, action, updated_at}` / 422 on illegal transition |
| `GET /v1/products/{id}/offers` | ✅ | `catalog` | query `limit?, offset?` | 200 `{offers:[…OfferResponse], count}` |
| `POST /v1/price-rules` | Yes | `catalog` | `{product_id, offer_id?, country_code?, jurisdiction_code?, amount_minor_units, currency_code, rounding_policy_id?, charge_structure?, billing_period?, catalog_version_id?, policy_version_id?, usage_unit?, usage_unit_size?}` | 201 `{id, status:"ACTIVE", created_at, updated_at, product_id, offer_id, amount_minor_units, currency_code, charge_structure, billing_period, effective_from, effective_to?, jurisdiction_code?, usage_unit?, usage_unit_size?}` / 400 if a USAGE_BASED rule has no valid unit |
| `GET /v1/price-rules/{id}` | ✅ | `catalog` | – | 200 PriceRuleResponse / 404 |
| `PATCH /v1/price-rules/{id}` | ✅ | `catalog` | `{amount_minor_units, currency_code, rounding_policy_id?, usage_unit?, usage_unit_size?}` (unit omitted = kept; a USAGE_BASED rule with no unit yet must send one; once set, the unit and size are fixed) | 200 `{price_rule_id, updated_at}` / 409 `USAGE_UNIT_LOCKED` if it tries to change a unit or size already set (create a new rule version instead) / 422 if immutable / on illegal edit / `usage_unit is required` |
| `GET /v1/products/{id}/price-rules` | ✅ | `catalog` | – | 200 `{price_rules:[…PriceRuleResponse], count}` |

> `catalog_version_id` is accepted on every product/offer/price-rule create body
> and echoed back downstream so rating always resolves the version active at
> event time; `effective_from` marks when that version's terms took effect.
> `amount_minor_units` is always an integer (never a decimal) per the platform
> money standard.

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

## Usage-based prices

A `USAGE_BASED` price rule must say what it is a price for. `usage_unit` is the base unit usage is measured in (`BYTES`, `SECONDS`, `UNITS`, `MESSAGES` or `CALLS`), and `usage_unit_size` is how many of them `amount_minor_units` covers (default 1). Examples: 250 GBP minor units per MiB is `usage_unit: BYTES, usage_unit_size: 1048576`; 5 per minute is `usage_unit: SECONDS, usage_unit_size: 60`. Rating-charging computes a postpaid charge as quantity / usage_unit_size x amount, rounded half up. Rules created before this change have no unit and are refused by rating until one is set. A unit can be set once on such a rule; after that it never changes, because changing it would change what the stored amount means for usage already rated under the rule. The gRPC `CreatePriceRule` has no unit field yet, so create usage-based rules over HTTP.
