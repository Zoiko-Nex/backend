# order-management-provisioning — Frontend API Integration Guide

Owns the order lifecycle and fulfilment: **Order → OrderItem → Provisioning →
SIM/eSIM**, orchestrated by a saga with compensating actions (ZN-ADR P1-5). For
seeded data and per-endpoint bodies see [`seed/SEED.md`](seed/SEED.md).

Invariants the UI must respect:
- **Auth via identity-tenancy.** No login here; send a Bearer JWT. Tenant/brand
  come from the token, never a header.
- **Exact money (ZN-ADR-011).** `order_items.amount_minor_units` is integer minor
  units + currency, never a float.
- **State machines.** Orders, provisioning and SIMs each have a strict lifecycle;
  illegal transitions return 422.
- **Catalog versioning.** Orders/items carry `catalog_version_id` so the price is
  reproducible against the catalog version active at order time.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8083` |
| Token issuer | identity-tenancy `http://localhost:8080` |
| gRPC `:50054` | Internal service-to-service only — not for the browser. |

## 2. Configuration

Backend environment variables (see [`.env.example`](.env.example)). Not all of
these are relevant to a frontend integrator, but `IDENTITY_JWKS_URL`/`ALLOW_DEV_JWT`
explain why auth may fail locally, and `ALLOWED_ORIGINS` explains CORS errors.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `GRPC_ADDR` | No | `:50054` | Internal gRPC listener (service-to-service only). |
| `HTTP_ADDR` | No | `:8083` | HTTP/REST gateway listener the frontend calls. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `POSTGRES_DSN` | **Yes** | *(none)* | PostgreSQL DSN, `ordering` schema. Empty/insecure DSN fails closed at boot. |
| `ALLOW_INSECURE_DB` | No | `false` | Local-dev-only escape hatch to permit `sslmode=disable` on `POSTGRES_DSN`. |
| `IDENTITY_JWKS_URL` | No* | *(empty)* | JWKS endpoint of identity-tenancy used to verify RS256 JWTs. *Effectively required — empty fails closed unless `ALLOW_DEV_JWT=true`. |
| `JWT_EXPECTED_ISSUER` | No | *(empty = skip check)* | Expected `iss` claim on incoming JWTs. |
| `JWT_EXPECTED_AUDIENCE` | No | *(empty = skip check)* | Expected `aud` claim on incoming JWTs. |
| `ALLOW_DEV_JWT` | No | `false` | Dev-only: self-mint/self-trust JWTs when `IDENTITY_JWKS_URL` is empty. Never enable outside isolated local/test. |
| `TEMPORAL_HOSTPORT` | No | `temporal:7233` | Temporal server address for the `OrderFulfilmentSaga` worker (P1-5 Sagas & Compensation). |
| `TEMPORAL_TASK_QUEUE` | No | `ORDER_TASK_QUEUE` | Task queue the saga worker polls. |
| `KAFKA_BROKERS` | No | *(empty)* | Comma-separated Kafka brokers for the transactional outbox relay. |

## 3. Auth — federated

Verifies RS256 JWTs against identity-tenancy's JWKS (`IDENTITY_JWKS_URL` on the
backend). Mint a dev token:

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → Bearer against :8083
```
Tenant is bound to the token. **No `X-Tenant-ID` header.**

## 4. Error envelope

```json
{ "code": "BUSINESS_RULE_VIOLATION", "message": "...", "details": {}, "correlation_id": "…", "retryable": false }
```

| HTTP | code | Meaning |
|---|---|---|
| 400 | `INVALID_INPUT` | Bad/missing field, malformed JSON, unknown action |
| 401 | `UNAUTHORIZED` | Token missing/expired/invalid |
| 404 | `NOT_FOUND` | Resource doesn't exist |
| 422 | `BUSINESS_RULE_VIOLATION` | Illegal lifecycle transition / invariant violation |
| 500 | `INTERNAL_ERROR` | Transient (`retryable:true`) |

## 5. Lifecycles (why you get 422)

- **Order:** `PENDING → VALIDATING → CONFIRMED → PROVISIONING → ACTIVE → COMPLETED`;
  `FAILED`/`CANCELLED` are compensation terminals. Drive via PATCH `{action}`:
  `VALIDATE`, `CONFIRM`, `START_PROVISIONING`, `ACTIVATE`, `COMPLETE`, `FAIL`, `CANCEL`.
- **Provisioning:** `PENDING → IN_PROGRESS → ACTIVATED → SUSPENDED ⇄ ACTIVATED →
  DEACTIVATED`; `FAILED` terminal. Actions: `START`, `ACTIVATE`, `SUSPEND`,
  `REACTIVATE`, `DEACTIVATE`, `FAIL`.
- **SIM:** `INVENTORY → ASSIGNED → ACTIVATED → SUSPENDED ⇄ ACTIVATED → TERMINATED`;
  `REPLACED` terminal. Actions: `ASSIGN`, `ACTIVATE`, `SUSPEND`, `REACTIVATE`,
  `TERMINATE`, `REPLACE`.

## 6. Endpoint matrix

All routes below require `Authorization: Bearer <token>` plus the `order` scope
and a tenant-bound token (`tenant`/`idempotent` middleware chains); mutating
routes additionally require a client-supplied `Idempotency-Key` header (P1-4).
No route reads `X-Tenant-ID` — tenant/brand come from the JWT. See
[`seed/SEED.md`](seed/SEED.md) §4 for full enum values and worked examples.

| Method & Path | Bearer? | Idempotency-Key? | Body | Success |
|---|:---:|:---:|---|---|
| `POST /v1/orders` | ✅ | ✅ | `{customer_id, account_id, subscriber_id, order_type, catalog_version_id, policy_version_id, jurisdiction_code, country_code, currency_code, trace_id}` | 201 order |
| `GET /v1/orders` | ✅ | – | query `limit,offset` | 200 `{items:[…]}` — every order for the caller's own tenant, most recent first. A `role_platform_admin` caller may set `X-Tenant-ID` to view a DIFFERENT tenant's orders, see §8 gotcha 1 |
| `GET /v1/orders/{id}` | ✅ | – | – | 200 order / 404 |
| `PATCH /v1/orders/{id}` | ✅ | ✅ | `{action: VALIDATE\|CONFIRM\|START_PROVISIONING\|ACTIVATE\|COMPLETE\|FAIL\|CANCEL, reason?}` | 200 `{id, status, updated_at}` / 422 |
| `POST /v1/orders/{id}/items` | ✅ | ✅ | `{product_id, offer_id, catalog_version_id, quantity, amount_minor_units, currency_code, trace_id}` | 201 order item |
| `GET /v1/orders/{id}/items` | ✅ | – | – | 200 `{items:[…]}` |
| `GET /v1/accounts/{id}/orders` | ✅ | – | query `limit,offset` | 200 `{items:[…]}` |
| `GET /v1/customers/{id}/orders` | ✅ | – | query `limit,offset` | 200 `{items:[…]}` |
| `POST /v1/provisioning` | ✅ | ✅ | `{order_id, customer_id, account_id, subscriber_id, product_id, network_identity, service_type, jurisdiction_code, trace_id}` | 201 provisioning record |
| `GET /v1/provisioning/{id}` | ✅ | – | – | 200 provisioning record / 404 |
| `GET /v1/orders/{id}/provisioning` | ✅ | – | – | 200 provisioning record / 404 when none started |
| `PATCH /v1/provisioning/{id}` | ✅ | ✅ | `{action: START\|ACTIVATE\|SUSPEND\|REACTIVATE\|DEACTIVATE\|FAIL, provider_ref?, network_identity?, reason?}` | 200 `{id, status, updated_at, network_identity, provider_ref}` / 422 |
| `POST /v1/sims` | ✅ | ✅ | `{iccid, eid, imsi, msisdn, sim_type, jurisdiction_code, trace_id}` | 201 SIM |
| `GET /v1/sims/{id}` | ✅ | – | – | 200 SIM / 404 |
| `PATCH /v1/sims/{id}` | ✅ | ✅ | `{action: ASSIGN\|ACTIVATE\|SUSPEND\|REACTIVATE\|TERMINATE\|REPLACE, customer_id?, account_id?, subscriber_id?, order_id?, msisdn?, reason?}` | 200 `{id, status, updated_at, msisdn}` / 422 |
| `GET /v1/customers/{id}/sims` | ✅ | – | query `limit,offset` | 200 `{items:[…]}` |

> `GET /health` is unauthenticated and not counted above (16 business routes total).

## 7. Saga / orchestration

Order fulfilment crosses domains (catalog → order → provision → activate). Each
state change emits a domain event via the transactional outbox; the Temporal
`OrderFulfilmentSaga` (`internal/workflow/`) coordinates the steps and compensates
on failure (no orphaned SIM, no phantom charge). The Temporal worker is not yet
wired into the server process.

## 8. Gotchas

1. **`X-Tenant-ID` is normally ignored** — tenant is bound to the JWT for every
   ordinary caller, regardless of what header they send. The one exception:
   a caller whose JWT carries `role_platform_admin` (or the legacy
   `Platform Owner` string) MAY set `X-Tenant-ID` (and optionally
   `X-Brand-ID`) to explicitly operate on a different tenant's data — this is
   what powers the platform console's cross-tenant Order Activity view.
   `role_tenant_admin` does **not** get this override; it is by definition
   scoped to that admin's own tenant.
2. **Need identity-tenancy running** for any call — its JWKS verifies your token.
3. **Money is integer minor units** on order items — never a decimal.
4. **Lifecycle actions are order-sensitive** — a fresh order must be VALIDATEd
   before CONFIRM, etc.; out-of-order actions return 422.
5. **404 returns `code: NOT_FOUND`**; illegal transition returns 422 with
   `BUSINESS_RULE_VIOLATION`.

## 9. Smoke-test

```bash
cd services/order-management-provisioning
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```
