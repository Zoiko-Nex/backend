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
| `GET /v1/products/{id}/carrier-mapping` | ✅ | `catalog` (read) | – | 200 CarrierMappingResponse / 404 — see [Carrier mapping and sellability](#carrier-mapping-and-sellability-issue-226) |
| `PUT /v1/products/{id}/carrier-mapping` | ✅ | `catalog` (write) | `{internal_sku?, carrier_code, billing_code}` | 200 CarrierMappingResponse (UNMAPPED, every fact cleared) / 400 / 409 `DUPLICATE_INTERNAL_SKU` / 422 `BLOCKED_INTERNAL_SKU` \| `CODE_IS_INTERNAL_SKU` |
| `POST /v1/products/{id}/carrier-mapping/carrier-proof` | ✅ | `catalog` (write) | `{reference}` | 200 CarrierMappingResponse / 409 `MAPPING_PREREQUISITE_MISSING` |
| `POST /v1/products/{id}/carrier-mapping/verification` | ✅ | `catalog` (write) | `{}` | 200 CarrierMappingResponse (VERIFIED) / 409 `MAPPING_PREREQUISITE_MISSING` without codes or carrier proof |
| `POST /v1/products/{id}/carrier-mapping/end-to-end-test` | ✅ | `catalog` (write) | `{result: PASSED\|FAILED, reference}` | 200 CarrierMappingResponse / 409 `MAPPING_PREREQUISITE_MISSING` |
| `POST /v1/products/{id}/carrier-mapping/commercial-approval` | ✅ | `catalog` (write) | `{reference}` | 200 CarrierMappingResponse / 409 `MAPPING_PREREQUISITE_MISSING` |
| `GET /v1/products/{id}/allowances` | ✅ | `catalog` (read) | – | 200 `{allowances: [{service, unlimited, amount?, unit?, after_limit?}], recorded_by?, recorded_at?}` / 404 |
| `PUT /v1/products/{id}/allowances` | ✅ | `catalog` (write) | `{allowances: [...]}`, the whole list | 200 as GET / 400 / 409 `ALLOWANCES_FIXED`. `service` is `DATA`, `HOTSPOT` (`GB` or `MB`, with `after_limit` `SLOWED` or `STOPS`), `CALLS` (`MINUTES`) or `TEXTS` (`MESSAGES`); one not listed is not included. Amounts stay as advertised, never converted. Withdraws the commercial approval. Fixed once the plan is on sale, except that a plan on sale with none recorded takes them once |
| `GET /v1/products/{id}/sellability` | ✅ | `catalogue:read` **or** `order:write` | – | 200 `{product_id, status, carrier_mapping_state, sellable, missing_conditions}` / 404 |
| `GET /v1/products/{id}/verified-carrier-codes` | ✅ | **machine** token with exactly `catalogue:carrier_codes:read` (no admin role or wildcard qualifies) | – | 200 `{product_id, brand_id, status, carrier_mapping_state, carrier_code, billing_code, mapping_verified_at, mapping_fingerprint, fingerprint_version}` / 403 `MACHINE_CREDENTIAL_REQUIRED` \| `UNAUTHORIZED` \| `BRAND_REQUIRED` / 404 / 422 `CARRIER_CODES_NOT_VERIFIED` — see [Verified carrier codes](#verified-carrier-codes-issue-230) |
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
6. **`sellable` cannot be sent.** Product create/update and every carrier
   mapping body refuse `sellable`, `carrier_mapping_state` and the mapping fields
   with 400 `SELLABILITY_NOT_SETTABLE`. Sellability is computed.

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

## Carrier mapping and sellability (issue #226)

An item a carrier must provision (for example a DriverX Voice Boost add-on)
cannot be sold or provisioned until four facts are recorded against its
carrier mapping:

1. **Carrier proof received:** `POST …/carrier-mapping/carrier-proof {reference}`
2. **Mapping verified:** `POST …/carrier-mapping/verification` (needs the codes and carrier proof)
3. **End-to-end test passed:** `POST …/carrier-mapping/end-to-end-test {result: "PASSED", reference}`
4. **Commercial approval recorded:** `POST …/carrier-mapping/commercial-approval {reference}`

The codes come first: `PUT …/carrier-mapping {internal_sku?, carrier_code, billing_code}`.

- **Three separate values.** `internal_sku` (the brand's SKU, e.g. `DXT0001`),
  `carrier_code` and `billing_code` are each recorded exactly as supplied. The
  catalogue never infers a code from a product name or a SKU sequence. A code
  equal to the item's own SKU is refused (`CODE_IS_INTERNAL_SKU`). `DXT0001`
  and `DXT0002` are never accepted as a carrier or billing code
  (`BLOCKED_INTERNAL_SKU`). An internal SKU is unique per tenant and brand.
- **Default state is `UNMAPPED`** for every new product of every type.
  `missing_conditions` lists what is still needed, from `CARRIER_MAPPING`,
  `CARRIER_PROOF`, `MAPPING_VERIFIED`, `END_TO_END_TEST` and
  `COMMERCIAL_APPROVAL`.
- **Changing the mapping starts again.** A new `PUT` clears the proof,
  verification, test and approval, and returns the mapping to `UNMAPPED`. New
  carrier proof withdraws an earlier verification. A later `FAILED` test makes
  the product unsellable until a `PASSED` one is recorded.
- **Recorded by whom.** Each fact stores its reference, time and the caller's
  token subject (`recorded_by`, `verified_by`, `approved_by`). The `reference`
  points at the evidence (a ticket, document id or test run). It is not the
  evidence itself.
- **`sellable` is computed**, both here and independently by the database
  (a generated column; migration `000004`). It is `true` only when the state is
  `VERIFIED`, both codes and carrier proof are recorded, the end-to-end test
  `PASSED` and commercial approval is recorded. No request can set it.
- **Existing products.** Migration `000004` left existing `ADDON` and `VAS`
  products `UNMAPPED` (unsellable until mapped). Existing products of other
  types became `EXEMPT_LEGACY` and keep selling. No product can become
  `EXEMPT_LEGACY` afterwards. Recording a mapping on an exempt product ends its
  exemption.
- **Enforced where it is sold.** Order Management calls
  `GET /v1/products/{id}/sellability` with the caller's own token before it
  creates an order item, a provisioning record or a retail activation for a
  product. It refuses unless the answer is `sellable: true`, and it also refuses
  when the catalogue cannot be reached. See
  [order-management-provisioning API.INTEGRATION.md](../order-management-provisioning/API.INTEGRATION.md).
- Every change writes an outbox event: `catalogue.product.carrier_mapping_recorded.v1`,
  `…carrier_proof_recorded.v1`, `…carrier_mapping_verified.v1`,
  `…end_to_end_test_recorded.v1` or `…commercial_approval_recorded.v1`. Each
  payload carries `carrier_mapping_state` and the database's `sellable`.
- Product responses (`GET /v1/products`, `GET /v1/products/{id}`) now include
  `carrier_mapping_state` and `sellable`. Offers and price rules are unchanged.

## Verified carrier codes (issue #230)

`GET /v1/products/{id}/verified-carrier-codes` gives Order Management the codes
it must expect the provider to receive for a retail activation. It is the only
route that discloses `carrier_code` and `billing_code` to a service.

- **Who may call it.** Only a machine token (`identity_type: Machine`, a
  service account's `client_credentials` token) whose roles grant
  `catalogue:carrier_codes:read` **explicitly**. A person's token is
  `403 MACHINE_CREDENTIAL_REQUIRED`. `catalogue:*`, `*`, tenant-admin and
  platform-admin roles do not qualify (`403 UNAUTHORIZED`). Order Management
  holds one such client per brand, with that scope and nothing else.
- **Tenant and brand isolation.** The product is read in the token's tenant and
  must belong to the token's brand; anything else is `404`. A token with no
  brand is `403 BRAND_REQUIRED`.
- **Only verified codes.** The answer is `200` only when the mapping is
  `VERIFIED`, the stored (database-generated) `sellable` is `true`, both codes
  are recorded and the verification time is known. Otherwise it is
  `422 CARRIER_CODES_NOT_VERIFIED` with `details.carrier_mapping_state`, and no
  code is disclosed. `EXEMPT_LEGACY` products therefore have no verified codes.
  The sellability route never returns codes.
- **`mapping_fingerprint`** (`"sha256:"` + 64 lower-case hex) identifies the
  exact mapping, and `fingerprint_version` (`1`) its serialization. Version 1
  hashes a compact JSON array of `[name, value]` pairs, in this order:
  `fingerprint_version`, `tenant_id`, `brand_id`, `product_id`, `internal_sku`,
  `carrier_code`, `billing_code`, `carrier_mapping_state`, `carrier_proof_ref`,
  `carrier_proof_recorded_at`, `carrier_proof_recorded_by`,
  `mapping_verified_at`, `mapping_verified_by`, `e2e_test_result`,
  `e2e_test_ref`, `e2e_test_recorded_at`, `e2e_test_recorded_by`,
  `commercial_approval_ref`, `commercially_approved_at`,
  `commercially_approved_by` (20 fields). HTML escaping is off and there is no
  trailing newline; identifiers are lower-cased; other strings are as stored;
  an unrecorded value is `null`; times are UTC, truncated to microseconds, as
  `2006-01-02T15:04:05.000000Z`. Product `status` is not part of it. Any change
  to a fingerprinted fact changes the fingerprint. The serialization is fixed
  by a golden test (`internal/domain/product/mapping_fingerprint_test.go`); a
  different serialization needs a new version.
