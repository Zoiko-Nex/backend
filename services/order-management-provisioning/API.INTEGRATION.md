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
| gRPC `:50054` | Internal service-to-service only — not for the browser. **Not usable today** — see §3.1. |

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
| `CUSTOMER_ACCOUNT_URL` | No* | `http://customer-account:8081` | Base URL of the customer-account service. `POST /v1/orders` validates `customer_id`/`account_id` against it (§3.2). *Effectively required: if customer-account is unreachable, order creation fails. |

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

Order items, order lifecycle calls and provisioning creation are all scoped to
the token's tenant. Another tenant's order returns `404 NOT_FOUND`, exactly like
a missing one, so its existence is not disclosed.

### 3.1 gRPC (`:50054`) — status and prerequisites

**The gRPC listener cannot serve real requests.** The message types in
`internal/delivery/grpc/pb/order.pb.go` are hand-written Go structs, not
`protoc`-generated messages. They do not implement `proto.Message`, and no
custom codec is registered, so grpc-go's default codec rejects every request
before any interceptor or handler runs. You get
`Internal: grpc: error unmarshalling request: … want proto.Message`, with or
without a token. A Go client cannot send these types either: marshalling fails
client-side. There is no `.proto` source for this service in the repository,
and no internal caller uses it. To fix it, author `order.proto` and generate
the code with `protoc`/`buf`. That is a separate, approved change, not part of
the tenant-isolation work.

**Authentication rules, ready for when the transport works.** These are enforced
in code and unit-tested, but they cannot be reached over the wire until the
transport above is fixed:
- Every RPC except `grpc.health.v1.Health/Check` requires
  `authorization: Bearer <identity-tenancy JWT>` metadata.
- The token is verified with the same verifier, `order` scope and tenant
  resolution as REST (`AuthenticateBearer`). A missing or invalid token is
  `Unauthenticated`.
- `x-tenant-id` metadata alone carries no authority. It is honoured only as the
  platform-admin override, for a verified platform-level role, as on REST.
- A `tenant_id` in a request body is never used. If it differs from the
  authenticated tenant, the call is `PermissionDenied`.

**TLS / mTLS prerequisite (not met).** The server is started with
`grpc.NewServer` and no transport credentials, so traffic, including bearer
tokens, would be plaintext. Under CLAUDE.md §11/§15, internal gRPC must use
mutual TLS. Before the gRPC listener is exposed beyond a local process, it needs:
1. A server certificate and key, and a CA bundle for client verification, from
   the platform's managed secret store. They must not be committed.
2. `grpc.Creds(credentials.NewTLS(...))` with `ClientAuth:
   tls.RequireAndVerifyClientCert`.
3. Agreement on how the mTLS peer identity relates to the bearer token.
   Service identity comes from mTLS; tenant identity still comes from the
   verified JWT.

None of this is implemented. Until it is, keep `:50054` unexposed.

### 3.2 Customer/account validation (CreateOrder) — dependency on customer-account

`POST /v1/orders` (and the gRPC `CreateOrder`) checks the supplied `customer_id` and
`account_id` with customer-account **before** anything is written:

1. OMP calls customer-account's existing `GET /v1/customers/{customer_id}` and
   `GET /v1/accounts/{account_id}`, forwarding the **caller's own bearer token**.
   customer-account derives the tenant from that token, so a customer or account of
   another tenant is not found.
2. The customer must exist for the token's tenant, and the account must exist for
   that tenant **and** belong to that customer.

Requirements and consequences:

- **The caller's token must also be accepted by customer-account.** Its routes
  require the `customer` scope, satisfied by any role containing `customer`, or by
  `role_tenant_admin` / `role_platform_admin` (also the legacy `Tenant Admin` /
  `Platform Owner`). A token with only the `order` scope can pass OMP's own check
  and still be refused by customer-account, and then the order is refused.
- **Platform-admin cross-tenant creation is refused.** With the `X-Tenant-ID`
  override (§8, item 1) the target tenant differs from the token's own tenant, which is
  the tenant customer-account checks against, so OMP refuses the order rather than
  validate against the wrong tenant.
- **Failure responses.** An unowned customer/account and a customer-account outage
  (unreachable, non-200 other than 404, invalid response) both currently return
  `422 BUSINESS_RULE_VIOLATION` (gRPC: `Internal`). Nothing is written in either case.
- IDs are compared exactly as customer-account returns them (lower-case UUIDs).

Provisioning (`POST /v1/provisioning`) and SIM assignment (`PATCH /v1/sims/{id}`
`ASSIGN`) then require their `customer_id`/`account_id` to equal the
tenant-verified order's, so they inherit this validation. Orders created before it
existed were not checked.

**This validates customers and accounts only, not subscribers.** customer-account
has no subscriber data, and subscriber ownership has no authoritative source yet;
see §6.1.

## 4. Error envelope

```json
{ "code": "BUSINESS_RULE_VIOLATION", "message": "...", "details": {}, "correlation_id": "…", "retryable": false }
```

| HTTP | code | Meaning |
|---|---|---|
| 400 | `INVALID_INPUT` | Bad/missing field, malformed JSON, unknown action |
| 401 | `UNAUTHORIZED` | Token missing/expired/invalid |
| 404 | `NOT_FOUND` | Resource doesn't exist, or belongs to another tenant |
| 422 | `BUSINESS_RULE_VIOLATION` | Illegal lifecycle transition / invariant violation |
| 500 | `INTERNAL_ERROR` | Transient (`retryable:true`) |
| 503 | `SUBSCRIBER_OWNERSHIP_UNAVAILABLE` | `POST /v1/provisioning` with a `subscriber_id`: subscriber ownership cannot be validated (see §6.1). Not a verdict on the subscriber |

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
| `PATCH /v1/sims/{id}` | ✅ | ✅ | `{action: ASSIGN\|ACTIVATE\|SUSPEND\|REACTIVATE\|TERMINATE\|REPLACE, customer_id?, account_id?, subscriber_id?, order_id?, msisdn?, reason?}`. `ASSIGN` requires `order_id`, and its parties must match the order (§6.1) | 200 `{id, status, updated_at, msisdn}` / 400 / 404 / 422 / 503 |
| `GET /v1/customers/{id}/sims` | ✅ | – | query `limit,offset` | 200 `{items:[…]}` |

> `GET /health` is unauthenticated and not counted above (16 business routes total).

### 6.1 Subscriber ownership — current limitation

**No subscriber ownership validation exists yet.** OMP must prove that a
`subscriber_id` belongs to the caller's tenant and to the order's customer and
account before it provisions against it. No ZoikoNex service currently owns
subscriber records or exposes a supported ownership lookup:

- `customer-account` owns parties, customers and accounts, but has no subscriber
  data or subscriber API.
- The integration-ecosystem provider lookup
  (`POST /v1/providers/provisioning/subscribers/lookup`) returns the provider's view
  of a line (state, plan, device), keyed by MSISDN/ICCID. It does not establish
  ZoikoNex tenant, customer or account ownership, and OMP does not treat it as if it
  did.

OMP therefore keeps subscriber ownership **fail-closed**. It does not trust the
`subscriber_id` in the request body, and it has no stand-in implementation.

**Behaviour of `POST /v1/provisioning` and `PATCH /v1/sims/{id}` `ASSIGN`**, in the
order the checks run. Both apply the same order-ownership rule. For `ASSIGN`,
`order_id` is required and the SIM must be the caller's tenant's. The SIM is loaded
through a tenant-scoped lookup, so another tenant's SIM is not found, exactly like a
missing one. That case currently returns **`422 BUSINESS_RULE_VIOLATION`** ("sim not
found") over HTTP, not 404, and `Internal` over gRPC, the same as for every other SIM
action. It does not disclose that the SIM exists.

| Request | Response |
|---|---|
| `ASSIGN` without `order_id` | `400 INVALID_INPUT` |
| Order missing, or another tenant's | `404 NOT_FOUND` |
| `customer_id` / `account_id` differ from the order's | `422 BUSINESS_RULE_VIOLATION` |
| `subscriber_id` differs from the order's (including present on one and empty on the other) | `422 BUSINESS_RULE_VIOLATION` |
| `subscriber_id` matches the order's and is non-empty | **`503 SUBSCRIBER_OWNERSHIP_UNAVAILABLE`**. Nothing is written. |
| No `subscriber_id`, and the order has none | Proceeds (`POST /v1/provisioning`: 201; `ASSIGN`: 200, subject to the SIM lifecycle) |

The 503 means *ownership could not be checked*, not *the subscriber is wrong*.
When an ownership source exists, a subscriber it rejects is reported as
`422 BUSINESS_RULE_VIOLATION`; 503 is kept for that source being unreachable. The
503 message is fixed and never includes the underlying cause. Retrying does not help
until the dependency below is delivered. Over gRPC the same condition is
`codes.Unavailable`, though the gRPC transport is not yet usable (§3.1).

**Dependency.** Lifting this requires (1) an architecture decision naming the
authoritative owner of subscriber records (the domain ownership documents
currently disagree: `architecture/domains/18-domain-ownership-map.md` and
`ZN-ADR-009`), and (2) an approved, versioned ownership-lookup contract from that
owner. OMP then implements `SubscriberOwnershipLookup`
(`internal/usecase/provisioning`) against that contract. No such service or
endpoint exists today, and OMP does not assume one.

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
