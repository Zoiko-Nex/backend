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
| `TEMPORAL_HOSTPORT` | No | `temporal:7233` | Temporal server address for the `OrderFulfilmentSaga` worker. Unused: the saga is not hosted (§7, issue #113). |
| `TEMPORAL_TASK_QUEUE` | No | `ORDER_TASK_QUEUE` | Task queue the saga worker would poll. Unused (§7). |
| `KAFKA_BROKERS` | No | *(empty)* | Comma-separated Kafka brokers for the transactional outbox relay. |
| `CUSTOMER_ACCOUNT_URL` | No* | `http://customer-account:8081` | Base URL of the customer-account service. `POST /v1/orders` validates `customer_id`/`account_id` against it (§3.2). *Effectively required: if customer-account is unreachable, order creation fails. |
| `CATALOGUE_URL` | No* | `http://product-catalogue-commercial:8082` | Base URL of the product catalogue. Order items, provisioning records and retail activations for a product are created only when the catalogue answers that the product is sellable (§3.3). *Effectively required: if the catalogue is unreachable, every such request is refused with `503 CATALOGUE_UNAVAILABLE`. |
| `EVIDENCE_LEDGER_GRPC_ADDR` | No* | *(empty)* | Evidence Ledger internal gRPC address. Manual task completion records evidence there (§6.2). *Required for manual fulfilment: when empty, `POST /v1/manual-tasks/{id}/complete` answers `503 EVIDENCE_UNAVAILABLE`. Uses mTLS from `GRPC_CLIENT_CERT_FILE`/`GRPC_CLIENT_KEY_FILE`. |
| `ORDERING_INTEGRATION_ECOSYSTEM_URL` | No* | *(empty)* | Base URL of the Integration Ecosystem. Retail order activation (§6.4) sends SIM activations and reads their status there. *Required for §6.4: with it, `ORDERING_IDENTITY_TOKEN_URL` or `ORDERING_PROVIDER_CREDENTIALS_FILE` empty, `POST /v1/order-activations` answers `503 ACTIVATION_UNAVAILABLE` and nothing else changes. |
| `ORDERING_IDENTITY_TOKEN_URL` | No* | *(empty)* | identity-tenancy `POST /oauth/v1/token`. OMP obtains a short-lived token per brand with the client-credentials grant. |
| `ORDERING_PROVIDER_CREDENTIALS_FILE` | No* | *(empty)* | Path to a mounted secret: a JSON array of `{tenant_id, brand_id, client_id, client_secret}`, one identity service account per brand with scope `integration:provider:invoke`. A token whose `tenant_id`/`brand_id` claims differ from its entry is refused, so one brand's credential can never act for another. Never commit it. |
| `ORDERING_CATALOGUE_CREDENTIALS_FILE` | No* | *(empty)* | Path to a mounted, read-only secret (compose mounts `ORDERING_SECRETS_DIR` at `/run/secrets/ordering`): a JSON array of `{tenant_id, brand_id, client_id, client_secret}`, one identity service account per brand whose **only** scope is `catalogue:carrier_codes:read` (issue #230, §6.5). Tokens are fetched from `ORDERING_IDENTITY_TOKEN_URL`. A token for another tenant or brand, a non-machine token, or one carrying any other role is refused before use. The service refuses to start if the file is invalid or a `client_id` also appears in `ORDERING_PROVIDER_CREDENTIALS_FILE`. *Required for §6.4: unset, every new retail activation is refused with `503 CARRIER_VERIFICATION_UNAVAILABLE`. Never commit it. |
| `ORDERING_ACTIVATION_WORKER_INTERVAL` | No | `15s` | How often the activation worker advances due activations (§6.4). |
| `ORDERING_ALLOW_NOOP_EVIDENCE` | No | `false` | Local development only: with no ledger address, complete manual tasks against the platform NoOp evidence client, which records nothing. Never enable outside isolated local/test. |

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

**Customers' records (closure item 12).** Reading orders, items, provisioning, SIMs and order activations, and the gRPC `Get`/`List` calls also needs the permission `customer:record:back-office`; tenant admins have it, and a service's own token passes. Everyone else gets 403 `IDENTITY_CHECK_NEEDED`: support staff check the customer's identity and use the customer page (customer-account). Every view by a person is logged as `customer.records.viewed`.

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

### 3.3 Product sellability — dependency on the catalogue (issue #226)

The catalogue owns whether a product may be sold. It is sellable only when its
carrier mapping is verified against carrier proof, an end-to-end test passed and
commercial approval is recorded. The exception is products marked
`EXEMPT_LEGACY` when the catalogue added this check. Before OMP writes anything
for a product it calls the catalogue's
`GET /v1/products/{product_id}/sellability`, forwarding the **caller's own
bearer token**. This happens on:

- `POST /v1/orders/{id}/items` and gRPC `AddOrderItem`;
- `POST /v1/provisioning` and gRPC `CreateProvisioningRecord`, when a
  `product_id` is given (a record naming no product has nothing to check);
- `POST /v1/order-activations`, for every item and for the activated product
  (through the two calls above).

It **fails closed**. The request is refused, and nothing is written, unless the
catalogue answers `sellable: true` for that product:

| Outcome | HTTP | gRPC |
|---|---|---|
| Catalogue says not sellable (for example an unmapped DriverX Voice Boost add-on) | `422 PRODUCT_NOT_SELLABLE` | `FailedPrecondition` |
| No such product in the caller's catalogue: unknown, another tenant's, or a hand-typed SKU such as `DXT0001` | `422 PRODUCT_NOT_IN_CATALOGUE` | `FailedPrecondition` |
| Catalogue unreachable, `CATALOGUE_URL` unset or wrong, non-200/404 answer, malformed answer, or no caller token | `503 CATALOGUE_UNAVAILABLE` | `Unavailable` |

Consequences:

- **Every product OMP orders or provisions must exist in the catalogue** under
  the same product id, for the caller's tenant, and be sellable.
- The caller's token must be accepted by the catalogue's sellability route,
  which needs `catalogue:read` or `order:write`. The `order:write` already
  needed for these routes is enough.
- **Platform-admin cross-tenant writes are refused** (`PRODUCT_NOT_IN_CATALOGUE`):
  the catalogue answers for the token's own tenant only.
- **DXT0001 and DXT0002 are never sent to the provider.** A product fulfilment
  route whose `plan_reference` or `billing_reference` is `DXT0001` or `DXT0002`
  (any case) is refused at `POST /v1/order-activations`
  (`422 PLAN_MAPPING_INVALID`). Migration `000014` stops such a route being
  registered. An activation that already holds one fails with
  `failure_code: PLAN_MAPPING_INVALID` before anything is sent, and its SIM
  returns to verified stock.

### 3.4 New order items need an ACTIVE product (issue #230)

`POST /v1/orders/{id}/items` and gRPC `AddOrderItem`, and so every retail
activation (§6.4), also require the product's catalogue `status` (from the same
sellability answer) to be `ACTIVE`:

| Outcome | HTTP | gRPC |
|---|---|---|
| Product sellable but not `ACTIVE` (for example `DRAFT` or `RETIRED`) | `422 PRODUCT_NOT_ACTIVE` | `FailedPrecondition` |
| The catalogue's answer carries no status | `503 CATALOGUE_UNAVAILABLE` | `Unavailable` |

Provisioning is unchanged: `POST /v1/provisioning` checks sellability only, so
an item ordered while its product was `ACTIVE` can still be provisioned after
the product is retired.

## 4. Error envelope

```json
{ "code": "BUSINESS_RULE_VIOLATION", "message": "...", "details": {}, "correlation_id": "…", "retryable": false }
```

| HTTP | code | Meaning |
|---|---|---|
| 400 | `INVALID_INPUT` | Bad/missing field, malformed JSON, unknown action |
| 401 | `UNAUTHORIZED` | Token missing/expired/invalid |
| 403 | `FORBIDDEN` | Manual task routes: the token lacks the exact `orders:fulfil_manual` permission, or is not a human token (§6.2) |
| 403 | `TASK_ASSIGNED_TO_ANOTHER_OPERATOR` | Manual task released, completed or failed by someone other than its claimant |
| 404 | `NOT_FOUND` | Resource doesn't exist, or belongs to another tenant (manual tasks: or another brand) |
| 409 | `MANUAL_FULFILMENT_REQUIRED` | Generic `ACTIVATE` on a MANUAL-routed provisioning record, or on an order with an open manual task: complete the manual task instead (§6.2) |
| 409 | `CONCURRENT_MODIFICATION` | The order, provisioning record or task changed between read and write (optimistic lock). Reload and retry |
| 409 | `TASK_STATE_CONFLICT` | Manual task transition not allowed from its current status (e.g. claiming a CLAIMED task, completing twice) |
| 409 | `FULFILMENT_STATE_CONFLICT` | The task's order is not `PROVISIONING` or its provisioning record is not `IN_PROGRESS`; or `START` of a policy-routed API record whose order is not `PROVISIONING` (§6.3) |
| 409 | `API_FULFILMENT_REQUIRED` | Generic `ACTIVATE` on a provisioning record created under a product route (§6.3): it is activated only by a confirmed provider response |
| 409 | `FULFILMENT_INCOMPLETE` | Order `ACTIVATE` for a brand enrolled in product routing: a product is missing, unclassified, inconsistent or not yet fulfilled. The message names the blocking product or record by id (§6.3) |
| 409 | `ORDER_ITEMS_CLOSED` | `POST /v1/orders/{id}/items` for a brand enrolled in product routing: the order has progressed beyond `CONFIRMED` (or is `FAILED`/`CANCELLED`), so its products can no longer change. The message carries the order id and status (§6.3) |
| 409 | `DUPLICATE_PROVISIONING` | The product of this order already has a policy-routed provisioning record that has not `FAILED` (§6.3) |
| 422 | `BUSINESS_RULE_VIOLATION` | Illegal lifecycle transition / invariant violation |
| 422 | `VALIDATION_FAILED` | Manual task input invalid (provider reference, network identity, notes, reason) |
| 422 | `PRODUCT_NOT_CLASSIFIED` | Enrolled brand: the product has no active fulfilment route. Nothing was written (§6.3) |
| 422 | `PRODUCT_NOT_ON_ORDER` | Enrolled brand: `product_id` is not an item of the order (§6.3) |
| 422 | `FULFILMENT_ROUTE_CONFLICT` | Enrolled brand: the request's `fulfilment_route` or `supplier_code` differs from the product's registered route (§6.3) |
| 422 | `IDEMPOTENCY_KEY_REUSED` | The `Idempotency-Key` was already used with a different request |
| 422 | `PRODUCT_NOT_SELLABLE` | The catalogue says the product may not be sold yet: its carrier mapping, carrier proof, end-to-end test and commercial approval are not all recorded. Nothing was written (§3.3) |
| 422 | `PRODUCT_NOT_IN_CATALOGUE` | The product does not exist in the caller's catalogue (or belongs to another tenant). Nothing was written (§3.3) |
| 422 | `BRAND_SETUP_INCOMPLETE` | The brand chose not to sell until its setup is complete, and it is not (identity-tenancy, Brand setup). Applies to a new order or activation of type `NEW_SERVICE`, `ADD_ON`, `UPGRADE`, `PORT_IN` or `ESIM_ACTIVATION`; changes, replacements, renewals and cancellations go on. Nothing was written |
| 422 | `BRAND_NOT_OWNED` | The brand of a new sale does not belong to the caller's tenant. Nothing was written |
| 409 | `IDEMPOTENCY_OUTCOME_UNKNOWN` | The first request with this `Idempotency-Key` never finished (its process stopped) and may have taken effect. Read the order's state before retrying with a new key |
| 500 | `INTERNAL_ERROR` | Transient (`retryable:true`) |
| 503 | `EVIDENCE_UNAVAILABLE` | Manual completion could not be recorded in the Evidence Ledger. Nothing changed; retry (`retryable:true`) |
| 502 | `API_FULFILMENT_FAILED` | `START` of a policy-routed API record: the provider gateway returned an error or no usable confirmation. The record is unchanged (§6.3) |
| 503 | `MANUAL_QUEUE_UNAVAILABLE` | MANUAL routing requested but the queue is not configured |
| 503 | `BRAND_CHECK_UNAVAILABLE` | Identity-tenancy could not say whether the brand may sell, so the sale was refused. Nothing was written; retry |
| 503 | `CATALOGUE_UNAVAILABLE` | Product sellability could not be established with the catalogue, so the product was refused. Nothing was written (§3.3) |
| 503 | `API_FULFILMENT_UNAVAILABLE` | `START` of a policy-routed API record: no provider gateway client is configured (true of every deployment today). Nothing was sent; the record stays `PENDING` (§6.3) |
| 503 | `FULFILMENT_ROUTING_UNAVAILABLE` | Product routing could not be resolved, or the order activation check could not be evaluated (policy, item, provisioning or task lookup unavailable). Nothing was written |
| 503 | `FULFILMENT_ROUTE_MISCONFIGURED` | The product's registered route cannot be acted on (e.g. a manual task type the queue does not support). Nothing was written |
| 503 | `SUBSCRIBER_OWNERSHIP_UNAVAILABLE` | `POST /v1/provisioning` with a `subscriber_id`: subscriber ownership cannot be validated (see §6.1). Not a verdict on the subscriber |

## 5. Lifecycles (why you get 422)

- **Order:** `PENDING → VALIDATING → CONFIRMED → PROVISIONING → ACTIVE → COMPLETED`;
  `FAILED`/`CANCELLED` are compensation terminals. Drive via PATCH `{action}`:
  `VALIDATE`, `CONFIRM`, `START_PROVISIONING`, `ACTIVATE`, `COMPLETE`, `FAIL`, `CANCEL`.
  For a brand enrolled in product routing, `ACTIVATE` is refused until every
  product is fulfilled (§6.3, `409 FULFILMENT_INCOMPLETE`), and items can be
  added only while the order is `PENDING`, `VALIDATING` or `CONFIRMED`
  (§6.3, `409 ORDER_ITEMS_CLOSED`).
- **Provisioning:** `PENDING → IN_PROGRESS → ACTIVATED → SUSPENDED ⇄ ACTIVATED →
  DEACTIVATED`; `FAILED` terminal. Actions: `START`, `ACTIVATE`, `SUSPEND`,
  `REACTIVATE`, `DEACTIVATE`, `FAIL`. A record on the `MANUAL` fulfilment route
  is activated only by completing its manual task; `ACTIVATE` on it is `409`.
  A record created under a product route on the `API` route is started and
  activated only from a provider response; `ACTIVATE` on it is `409` (§6.3).
- **Manual task:** `OPEN → CLAIMED → COMPLETED | FAILED`; `CLAIMED → OPEN`
  (release); `OPEN | CLAIMED → CANCELLED`. See §6.2.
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
| `POST /v1/provisioning` | ✅ | ✅ | `{order_id, customer_id, account_id, subscriber_id, product_id, network_identity, service_type, jurisdiction_code, trace_id, fulfilment_route?, supplier_code?}`. `fulfilment_route` is `API` (default) or `MANUAL`; `MANUAL` requires `supplier_code` (e.g. `BT_OPS`, `^[A-Z][A-Z0-9_]{1,63}$`). For a brand enrolled in product routing (§6.3) the route and supplier come from the product's registered route: omit them, and `product_id` must be an item of the order | 201 provisioning record (now with `fulfilment_route`, `supplier_code`) / 409 / 422 / 503 |
| `GET /v1/provisioning/{id}` | ✅ | – | – | 200 provisioning record / 404 |
| `GET /v1/orders/{id}/provisioning` | ✅ | – | – | 200 provisioning record / 404 when none started |
| `PATCH /v1/provisioning/{id}` | ✅ | ✅ | `{action: START\|ACTIVATE\|SUSPEND\|REACTIVATE\|DEACTIVATE\|FAIL, provider_ref?, network_identity?, reason?}` | 200 `{id, status, updated_at, network_identity, provider_ref}` / 422 |
| `POST /v1/sims` | ✅ | ✅ | `{iccid, eid, imsi, msisdn, sim_type, jurisdiction_code, trace_id}` | 201 SIM |
| `GET /v1/sims/{id}` | ✅ | – | – | 200 SIM / 404 |
| `PATCH /v1/sims/{id}` | ✅ | ✅ | `{action: ASSIGN\|ACTIVATE\|SUSPEND\|REACTIVATE\|TERMINATE\|REPLACE, customer_id?, account_id?, subscriber_id?, order_id?, msisdn?, reason?}`. `ASSIGN` requires `order_id`, and its parties must match the order (§6.1) | 200 `{id, status, updated_at, msisdn}` / 400 / 404 / 422 / 503 |
| `GET /v1/order-figures` | ✅ | – | query `brand_id,from,to` | 200 `{months[{month, orders, new_lines}], lines_active, lines_suspended, lines_internal, sims_in_stock}`. Internal lines are only in `lines_internal`. Months are `YYYY-MM` in UTC, 24 at most; `new_lines` are activations the carrier confirmed |
| `POST /v1/holder-lookups` | – | – | `{by: SIM\|PHONE\|ORDER, value}`: ICCID, line number (live lines only), order id or external reference | 200 `{customer_ids:[…]}`, 50 at most. **Service only**, scope `platform:order:holder`, tenant in `X-Tenant-ID` |
| `GET /v1/customer-records/{id}/orders`, `…/sims` | – | – | query `limit,offset` | As `/v1/customers/{id}/orders` and `/sims`. **Service only**, scope `platform:order:customer-record`, tenant in `X-Tenant-ID` |
| `GET /v1/customer-records/{id}/lines/{sim}` | – | – | – | 200 `{sim_id, msisdn, iccid, sim_type, status, product_id?, line_references, open_action?}`. `line_references` is all that billing may have filed the line's plan under, earlier SIMs too. **Service only**, scope `platform:order:line-action` |
| `GET /v1/customer-records/{id}/lines/{sim}/usage` | – | – | – | 200 `{read_at, buckets[{category, scope, limit, used, remaining: {amount, unit}, blocked, expires_at?}]}`: read from the carrier now, in its own units; nothing is kept or charged from it / 409 `NO_USAGE` (not in service) / 502 `CARRIER_UNAVAILABLE` / 503 `NOT_CONFIGURED`. Same scope |
| `POST /v1/customer-records/{id}/lines/{sim}/esim-code` | – | – | `{check_id, check_method, actor}` | 200 `{media_type, image_base64}`: the code the phone scans, read from the carrier now and never stored. Who asked is written to the Evidence Ledger first; without it nothing is shown / 409 `NO_ESIM` / 502 `CARRIER_UNAVAILABLE` / 503 `EVIDENCE_UNAVAILABLE`. Same scope |
| `GET /v1/customer-records/{id}/line-actions` | – | – | – | 200 `{line_actions}`, newest 30. Same scope |
| `POST /v1/customer-records/{id}/line-actions` | – | in the body | `{request_key, sim_id, kind: SUSPEND\|RESUME\|CHANGE_SIM\|CHANGE_PLAN\|CHANGE_NUMBER\|TURN_OFF, reason, new_sim_type?, new_iccid?, postal_code? (CHANGE_NUMBER: the area the carrier picks from), product_id?, price_rule_id?, plan_name?, subscription_id?, check_id, check_method, actor}` | 200 the action, `REQUESTED`; the same `request_key` answers the same action / 409 `LINE_ACTION_OPEN`, `LINE_ACTION_NOT_POSSIBLE`, `SIM_NOT_AVAILABLE`, `NO_SIM_AVAILABLE` / 422 `PLAN_MAPPING_INVALID` / 503 `NOT_CONFIGURED`, `EVIDENCE_UNAVAILABLE`. A worker sends it and reads the carrier's record: `SENT`, then `DONE`, `REFUSED` or `NEEDS_ATTENTION`. Same scope; customer-account checks the customer and the member of staff first |
| `POST …/line-actions/{action}/close` | – | – | `{reason, actor}` | 200 the action. Only `NEEDS_ATTENTION`; the carrier's record is read once more first, and must be readable. Same scope |
| `GET /v1/customers/{id}/sims` | ✅ | – | query `limit,offset` | 200 `{items:[…]}` |

> `GET /health` is unauthenticated and not counted above (16 business routes
> here, plus the 7 manual fulfilment routes in §6.2 and the 6 retail activation
> and SIM inventory routes in §6.4: 29 in total).

Every transition now records the verified token subject (`sub`) as `updated_by`
on the order and provisioning record, and both are written under an optimistic
lock on `version`: a write that lost a race returns `409 CONCURRENT_MODIFICATION`
instead of silently overwriting.

### 6.2 Manual fulfilment queue (issue #68)

Some fulfilment steps have no supplier API (for example EE Mobile activation
handled by BT Ops). Such work is routed **explicitly** to a manual queue; it is
never inferred from a provider error or a missing connector.

**Flow**

1. Create the provisioning record with `"fulfilment_route": "MANUAL", "supplier_code": "BT_OPS"`.
   Omitting the route keeps today's API behaviour exactly.
2. Move the order to `PROVISIONING` (`START_PROVISIONING`), then `START` the
   provisioning record. For a MANUAL record that opens one `MOBILE_ACTIVATION`
   task in the same transaction (at most one open task per record). The order
   must be `PROVISIONING`, otherwise `START` is `409 FULFILMENT_STATE_CONFLICT`.
3. An operator claims the task, does the work at the supplier, then completes it
   with the supplier's reference. In one database transaction the task becomes
   `COMPLETED`, the provisioning record `ACTIVATED` (with `provider_ref` and
   `network_identity`) and the order `ACTIVE`, through their normal domain
   transitions. Completion does not move the order to `COMPLETED`.
4. If the supplier cannot do it, the operator fails the task: task `FAILED`,
   provisioning `FAILED`, order `FAILED`.

While a task is open, generic `ACTIVATE` on the provisioning record or the order
is `409 MANUAL_FULFILMENT_REQUIRED`. Failing or cancelling the order, or failing
the provisioning record, through the generic routes cancels the open task in the
same transaction.

**Authorisation.** These routes do **not** use the `order` scope. They require
the exact permission `orders:fulfil_manual` in the token's `roles` claim, on a
human (`identity_type: Human`) token with a subject. A role whose name merely
contains "order", and `role_tenant_admin`/`role_platform_admin`, are refused
(`403 FORBIDDEN`). Grant it in identity-tenancy to named internal staff through
an ordinary role or group policy rule
`{"effect":"allow","action_pattern":"orders:fulfil_manual","resource_pattern":"*"}`
(catalogued by identity-tenancy migration 000017). A wildcard (`*`) policy does
not confer it, because wildcard holders are issued the admin roles instead.

**Isolation.** Tenant and brand come from the token. A brand-scoped token sees
only its brand's tasks; a token with no brand (or the zero-UUID tenant-level
brand) sees every brand of its tenant. Another tenant's or brand's task is `404`.
Only the claimant may release, complete or fail a claimed task (`403
TASK_ASSIGNED_TO_ANOTHER_OPERATOR`). The operator recorded everywhere is the
token `sub`.

| Method & Path | Idempotency-Key? | Body | Success |
|---|:---:|---|---|
| `GET /v1/manual-tasks` | – | query `status` (`OPEN\|CLAIMED\|COMPLETED\|FAILED\|CANCELLED`), `supplier_code`, `limit`, `offset` | 200 `{items:[task], limit, offset}`, oldest first |
| `GET /v1/manual-tasks/{id}` | – | – | 200 task with `actions` (audit trail) / 404 |
| `GET /v1/orders/{id}/manual-tasks` | – | – | 200 `{items:[task]}` |
| `POST /v1/manual-tasks/{id}/claim` | ✅ | – | 200 task (`CLAIMED`, `assigned_to` = you) / 409 if already claimed |
| `POST /v1/manual-tasks/{id}/release` | ✅ | `{reason?}` | 200 task (`OPEN`) |
| `POST /v1/manual-tasks/{id}/complete` | ✅ | `{provider_reference, network_identity?, operator_notes?}`. `provider_reference`: 1–128 printable chars. `network_identity`: 6–32 digits, optional `+`; may be omitted only if the provisioning record already has one | 200 task (`COMPLETED`, `evidence_id`) / 409 / 422 / 503 |
| `POST /v1/manual-tasks/{id}/fail` | ✅ | `{reason, operator_notes?}` | 200 task (`FAILED`) |

`operator_notes` (≤2000 chars) are for operations staff only. **Do not put
customer personal data in them.** They are never copied into events or
evidence.

**Idempotency.** Every mutation requires `Idempotency-Key`. Repeating the same
key with the same body returns the original response (`Idempotent-Replay: true`)
without acting again; the same key with a different body is `422
IDEMPOTENCY_KEY_REUSED`. Independently of keys, a second completion of a task is
`409 TASK_STATE_CONFLICT` and cannot activate the order again.

**Evidence.** Completion appends an evidence record to the Evidence Ledger
(aggregate `ManualFulfilmentTask`, producer `order-management-provisioning`)
while the rows are locked and before anything is written, and stores the
returned `evidence_id` on the task, the provisioning record and the order in the
same transaction. The ledger is a separate service, so its append is not part of
the database transaction: if the ledger fails nothing is written (`503`,
retryable); if the local commit fails after the ledger accepted the record, a
retry builds the same deterministic `event_id` and the ledger returns the record
it already holds (evidence-ledger migration 000003), so one completion never has
two evidence records. The evidence payload carries task, order, provisioning,
supplier, operator and the supplier reference; it carries no operator notes and
no network identity.

**Events** (ordering outbox, same transaction as each change):
`ordering.manual_task.created.v1`, `.claimed.v1`, `.released.v1`,
`.completed.v1`, `.failed.v1`, `.cancelled.v1`. Payload: `task_id, tenant_id,
brand_id, order_id, provisioning_id, supplier_code, task_type, status,
previous_status, event_type, actor, assigned_to, provider_reference,
evidence_id, reason, data_residency_region, jurisdiction_code, correlation_id,
causation_id, timestamp`. Completion and failure also emit the existing
provisioning and order events (`provisioning.record.activated.v1` /
`ordering.order.activated.v1`, or the `failed` pair) exactly as the generic
routes do.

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

### 6.3 Product fulfilment routing (issue #70)

For a brand **enrolled** in product routing, the server decides how each
product is fulfilled, from the authenticated tenant, the order's brand and the
product. The caller does not choose. Brands that are not enrolled keep the
behaviour in §6.2 exactly: caller-selected route, `API` when omitted.

> **D03 classifications are pending.** No authoritative Zoiko Telecom product
> matrix is present in this repository, so no product is classified and no
> brand is enrolled by any migration, seed or code path. Every value in the
> tests is synthetic. Nothing changes for any brand until the configuration
> below is registered.

**Registering routes.** Routes are tenant configuration held in two tables
that OMP owns (migration `000006`). There is no HTTP API for them; they are
changed through a reviewed, environment-specific change by platform
operations.

- `ordering.product_fulfilment_routes`: at most one `ACTIVE` row per
  `(tenant_id, brand_id, product_id)`, holding `fulfilment_route` (`API` or
  `MANUAL`), `supplier_code` (required for `MANUAL`, optional for `API`,
  `^[A-Z][A-Z0-9_]{1,63}$`) and, for `MANUAL` only, `manual_task_type`. The
  database accepts only `MOBILE_ACTIVATION`, the one task type the manual queue
  supports. A row is never edited or deleted (trigger-enforced): to change a
  decision, set its `status` to `RETIRED` and insert a new row.
- `ordering.fulfilment_routing_enrolments`: one live row per
  `(tenant_id, brand_id)` turns enforcement on for that brand. Soft-delete it
  (`deleted_at`) to turn enforcement off.

Register every product of the brand **before** enrolling it. Once a brand is
enrolled, a product without a route is refused.

```sql
-- Placeholders only. Values come from the approved product matrix.
INSERT INTO ordering.product_fulfilment_routes
    (tenant_id, brand_id, product_id, fulfilment_route, supplier_code, manual_task_type, created_by, correlation_id)
VALUES (:tenant_id, :brand_id, :product_id, 'MANUAL', :supplier_code, 'MOBILE_ACTIVATION', :change_ref, :change_ref);

INSERT INTO ordering.fulfilment_routing_enrolments (tenant_id, brand_id, created_by, correlation_id)
VALUES (:tenant_id, :brand_id, :change_ref, :change_ref);
```

**`POST /v1/provisioning` for an enrolled brand**, in the order the checks run
(after the order-ownership checks in §6.1). Nothing is written on any refusal.
The gRPC `CreateProvisioning` applies the same rules.

| Request | Response |
|---|---|
| Order missing or another tenant's; or a brand-scoped caller provisioning another brand's order where either brand is enrolled | `404 NOT_FOUND` |
| No `product_id` | `400 INVALID_INPUT` |
| `product_id` is not an item of the order | `422 PRODUCT_NOT_ON_ORDER` |
| The product has no `ACTIVE` route for this tenant and brand (unclassified or retired) | `422 PRODUCT_NOT_CLASSIFIED`. No route is defaulted |
| `fulfilment_route` or `supplier_code` given and different from the registered route (exact, upper-case values) | `422 FULFILMENT_ROUTE_CONFLICT` |
| Registered route unusable (e.g. unsupported manual task type) | `503 FULFILMENT_ROUTE_MISCONFIGURED` |
| Policy store or order-item lookup unavailable | `503 FULFILMENT_ROUTING_UNAVAILABLE` |
| `MANUAL` route and the manual queue is not configured | `503 MANUAL_QUEUE_UNAVAILABLE` |
| The product already has a non-`FAILED` policy-routed record on this order | `409 DUPLICATE_PROVISIONING` |
| Otherwise | `201`, with the registered `fulfilment_route` and `supplier_code`; `brand_id` is the order's |

A request replayed with the same `Idempotency-Key` returns the stored response
and creates nothing. A tenant-level token (no brand) is routed by the order's
brand. The record keeps the route it was created under (`routing_policy_id`,
fixed by the database), so retiring a route later does not change records
already created.

**MANUAL vs API.**

- **MANUAL** continues exactly as §6.2 from step 2: `START` opens one
  `MOBILE_ACTIVATION` task for the registered supplier in the same transaction,
  and only completing the task (operator, evidence, state transitions) activates
  the record and the order.
- **API** is a classification, not proof that a provider was called. `START`
  calls the provider gateway client, and the record changes only on a real
  provider response:

  | Gateway outcome | Result |
  |---|---|
  | No client configured (every deployment today) | `503 API_FULFILMENT_UNAVAILABLE`; nothing sent; record stays `PENDING` |
  | Error, or no usable response (no supplier reference, unknown outcome) | `502 API_FULFILMENT_FAILED`; record unchanged; a retry sends the same idempotency key (the provisioning id) |
  | `ACCEPTED` | `IN_PROGRESS`, with `provider_ref` set to the supplier reference |
  | `COMPLETED` | `ACTIVATED` |

  The order must be `PROVISIONING`. Generic `ACTIVATE` on such a record is
  always `409 API_FULFILMENT_REQUIRED`, so a caller-supplied `provider_ref`
  can never mark it provisioned.

**Order activation.** For an enrolled brand (the order's brand), the order
becomes `ACTIVE` only when every product on it is fulfilled. The same check
guards both paths that activate an order: `PATCH /v1/orders/{id}` `ACTIVATE`
and manual task completion. It reads only the request's tenant, the order's
brand, the order's items, its provisioning records, its manual tasks and the
registered routes; nothing in the request body (such as a `provider_ref`) is
consulted. Activation is refused (`409 FULFILMENT_INCOMPLETE`) unless:

- the order has at least one item, and every product on it has an `ACTIVE`
  route;
- each product has exactly one provisioning record that has not `FAILED`
  (failed attempts are ignored, so a product can be retried), created under a
  product route, on the order's tenant and brand, and on the route and supplier
  currently registered for the product (a record left on a retired route that
  was replaced by a different one blocks);
- that record is `ACTIVATED` (not pending, in progress, suspended or
  deactivated) and has a provider reference. An `API` record reaches
  `ACTIVATED` only from an adapter response (generic `ACTIVATE` is refused);
- for a `MANUAL` record, its manual task is `COMPLETED` by the same supplier
  with an `evidence_id`, and no task for it is still open;
- no live record exists for a product that is not on the order.

The order's quantity per product is not considered: one record fulfils a
product. When a manual task is completed but other products are still
outstanding, the provisioning record is activated and the order stays
`PROVISIONING`; it becomes `ACTIVE` when the last manual task completes, or
through `ACTIVATE` once the remaining products are fulfilled. If the check
cannot be evaluated, both paths return `503 FULFILMENT_ROUTING_UNAVAILABLE`.
Brands that are not enrolled activate exactly as before.

**Adding items.** For an enrolled brand, `POST /v1/orders/{id}/items` is
accepted only while the order is `PENDING`, `VALIDATING` or `CONFIRMED`; from
`PROVISIONING` onwards, and on a `FAILED` or `CANCELLED` order, it is
`409 ORDER_ITEMS_CLOSED`, so the product set the activation check reads is fixed
once provisioning starts. Item addition locks the order row, as both activation
paths do, so it cannot interleave with an activation: whichever takes the lock
first finishes before the other reads the order. If enrolment cannot be read the
request is `503 FULFILMENT_ROUTING_UNAVAILABLE`. Brands that are not enrolled
add items exactly as before.

**Database-backed tests.** The `integration`-tagged tests in
`internal/repository/postgres` (migration 000005/000006 constraints, routing
repository, order activation check, and the order row lock between item
addition and activation) run in CI against PostgreSQL 16 in the
"Order Management · PostgreSQL Integration Tests" job, which applies the
migrations with golang-migrate, round-trips the newest migration, and fails if
any test skips. Locally:

```sh
OMP_INTEGRATION_DSN='postgres://…/omp?sslmode=disable' go test -tags integration ./internal/repository/postgres/ -run Integration -v
```

**Why no API client exists.** OMP has no supported way to reach the BT
Wholesale adapter (issue #69). The Integration Ecosystem's canonical provider
gateway is wired in-process only: it has no northbound API, there is no
service-to-service authentication scheme OMP could use, and the raw
`POST /v1/connectors/{id}/invoke` endpoint refuses broadband writes by design.
Broadband writes and qualification also remain disabled in the Integration
Ecosystem. OMP therefore defines the port it needs (`APIFulfilmentClient` in
`internal/usecase/provisioning`) and wires none.

**Still required before Zoiko Telecom products are activated.**

1. **The D03 product matrix.** For each product: tenant, brand, catalogue
   `product_id`, `API` or `MANUAL`, supplier code and, for `MANUAL`, the manual
   work type. Then register the routes and enrol the brand as above.
2. **Manual task types.** The queue supports `MOBILE_ACTIVATION` only. A
   `MANUAL` product needing other operator work (for example a broadband
   installation) needs a new task type in the queue first. Until then such a
   route cannot be registered.
3. **API fulfilment.** For `API` products: a versioned northbound contract in
   the Integration Ecosystem for canonical fulfilment on behalf of a tenant and
   brand; service-to-service authentication for OMP (mTLS / service identity,
   P1-14); idempotency on the provisioning id; a completion path for `ACCEPTED`
   requests (provider status notifications; no inbound callback route exists);
   and broadband writes enabled in the Integration Ecosystem with its site
   contact resolver. Until then `API` products of an enrolled brand cannot be
   started through `POST /v1/provisioning`. Mobile SIM activation for retail
   orders has its own path, §6.4.

### 6.4 Retail order activation (Zoiko Mobile USA, DriverX Mobile)

One call turns an authorised retail order into an activated line. The website
never calls MVNO-C: OMP calls the Integration Ecosystem's canonical
`POST /v1/providers/provisioning/sims/activate` under the brand's own service
identity, and the existing MVNO-C adapter does the rest. The full contract for
website developers is
[`docs/retail-order-activation-contract.md`](../../docs/retail-order-activation-contract.md).

| Method & Path | Scope | Idempotency-Key? | Body | Success |
|---|---|:---:|---|---|
| `POST /v1/order-activations` | `order` | ✅ | `{external_order_reference, customer_id, account_id, catalog_version_id, product_id, items[{product_id, offer_id?, quantity, amount_minor_units}], sim_type: PHYSICAL\|ESIM, iccid?, postal_code, emergency_address?{street1, street2?, city, state, postal_code}, payment{provider, authorization_reference, amount_minor_units, currency_code}, country_code?, jurisdiction_code?}`. Unknown fields are refused | `201` activation (created) / `200` the same activation (identical resubmission) |
| `GET /v1/order-activations/active` | `order` | – | `?cursor&page_size` (max 500) | `200 {data[{activation_id, brand_id, msisdn, iccid, plan_reference, confirmed_at}], next_cursor}`: the live (ACTIVE) lines and the plan each is billed on, for revenue-assurance's carrier to billing check |
| `GET /v1/order-activations/{id}` | `order` | – | – | `200` activation / `404` |
| `GET /v1/order-activations?external_order_reference=…` | `order` | – | – | `200` activation / `404` — the recovery path after a lost response |
| `POST /v1/sim-inventory/imports` | `order:sim-inventory` | ✅ | `{batch_reference, jurisdiction_code?, sims[{iccid, sim_type, eid?}]}` (1–5000) | `200 {added, already_held[], refused_held_by_another_tenant[], batch_reference, provider_verification: "UNVERIFIED"}` |
| `POST /v1/sim-inventory/verifications` | `order:sim-inventory` | – | `{verifications[{iccid, result: VERIFIED\|REJECTED, evidence_reference}]}` | `200 {recorded, not_found_or_not_in_inventory[]}` |
| `GET /v1/sim-inventory/summary` | `order:sim-inventory` | – | – | `200 {summary[{status, provider_verification, sim_type, count}]}` |
| `POST /v1/sim-inventory/batches` | `order:sim-inventory` | ✅ | `{batch_reference, source_account, source_file_name, source_file_sha256, snapshot_at, jurisdiction_code?, rows[{iccid, sim_type, eid?, provider_status?, on_carrier_line?}]}` (1–50000) | `201` batch (STAGED) / `200` the same batch (same reference and file) / `409` reference used for another file |
| `GET /v1/sim-inventory/batches` | `order:sim-inventory` | – | `?page_size` | `200 {data[batch]}` newest first |
| `GET /v1/sim-inventory/batches/{id}` | `order:sim-inventory` | – | – | `200` batch with control totals / `404` |
| `GET /v1/sim-inventory/batches/{id}/rows` | `order:sim-inventory` | – | `?outcome=ACCEPTED\|QUARANTINED\|DUPLICATE&page_size&offset` | `200 {data[{row_number, iccid, sim_type, eid, provider_status, outcome, reason}]}` |
| `POST /v1/sim-inventory/batches/{id}/approve` | `order:sim-inventory` | ✅ | `{version, note}` | `200` batch APPROVED with `published_rows`, `already_held_rows`, `refused_other_tenant` / `409` not STAGED or stale version |
| `POST /v1/sim-inventory/batches/{id}/reject` | `order:sim-inventory` | ✅ | `{version, note}` | `200` batch REJECTED; nothing published |
| `GET /v1/sim-shipments?status=` | `order:sim-inventory` | – | – | `200 {shipments[]}` of the token's brand, at most 100. Status `TO_PACK`, `SENT`, `DELIVERED`, `RETURNED`, `LOST` or `CANCELLED` |
| `POST /v1/sim-shipments/{id}/move` | `order:sim-inventory` | ✅ | `{status, version, iccid?, courier?, tracking_number?, note?}`: SENT needs `iccid` and `courier`; CANCELLED, RETURNED and LOST need `note` | `200` the shipment / 409 `SHIPMENT_NOT_POSSIBLE`, `STALE_VERSION` / 503 `EVIDENCE_UNAVAILABLE` |
| `POST /v1/sim-inventory/custody` | `order:sim-inventory` | ✅ | `{upload_reference, changes[{iccid, custody_state, location?, reason}]}` (1-5000) | `200 {applied, refused, results[{iccid, applied, from_state, to_state, refusal?}]}`: each change stands alone |
| `GET /v1/sim-inventory/custody/{iccid}` | `order:sim-inventory` | – | – | `200 {data[{from_state, to_state, location, reason, upload_reference, created_at, created_by}]}` (the token's brand only; another brand's SIM gives an empty list) / `400 BRAND_REQUIRED` |
| `POST /v1/sim-inventory/stock-counts` | `order:sim-inventory` | ✅ | `{count_reference, location_code, counted_by, counted_at, declared_total, iccids[string]}` (1-50,000; body ≤ 2 MiB) | `201` count with totals and finding totals / `200` the stored count (same reference and payload) / `400 BRAND_REQUIRED`, `CONTROL_TOTAL_MISMATCH`, `TOO_MANY_LINES`, `INVALID_INPUT`, `INVALID_JSON` / `409 COUNT_REFERENCE_CONFLICT` / `413 PAYLOAD_TOO_LARGE` |
| `GET /v1/sim-inventory/stock-counts` | `order:sim-inventory` | – | `?location_code&page_size&offset` | `200 {data[count]}` newest first |
| `GET /v1/sim-inventory/stock-counts/{id}` | `order:sim-inventory` | – | – | `200` count / `404` (also another tenant's or brand's count) |
| `GET /v1/sim-inventory/stock-counts/{id}/findings` | `order:sim-inventory` | – | `?category&scope&page_size&offset` | `200 {data[{finding_id, category, scope, iccid, line_numbers, sim_id?, observed?}]}` / `404` |
| `GET /v1/sim-inventory/stock-counts/{id}/lines` | `order:sim-inventory` | – | `?outcome=VALID\|INVALID\|DUPLICATE&page_size&offset` | `200 {data[{line_number, submitted_iccid, iccid, outcome}]}` / `404` |

Tenant and brand come from the token, never the body. `POST /v1/order-activations`
additionally requires a **machine** token (`identity_type: Machine`, i.e. the
brand's service account via `client_credentials`); a person's token is
`403 MACHINE_CREDENTIAL_REQUIRED`. The specification is in
[`internal/delivery/http/openapi.yaml`](internal/delivery/http/openapi.yaml)
and [`docs/openapi/order-management-provisioning.yaml`](../../docs/openapi/order-management-provisioning.yaml).

**SIM import batches (issue #192; MVNO-C business flows section 4).** A carrier
export is staged before any SIM enters stock, and only an approved batch is
published:

1. **Stage** records the source account, file name, the file's SHA-256 and the
   snapshot time, and gives every row an outcome: `ACCEPTED`; `QUARANTINED` with a
   reason (`INVALID_ICCID`, `INVALID_SIM_TYPE`, `HELD_BY_ANOTHER_TENANT`,
   `HELD_BY_ANOTHER_BRAND` for another brand of the same tenant, `ON_CARRIER_LINE`
   when the carrier's line report lists the SIM on a line: `on_carrier_line`); or
   `DUPLICATE` (`DUPLICATE_IN_FILE`, the first occurrence is judged). The control
   totals are stored and enforced by the database: `total_rows = accepted_rows +
   quarantined_rows + duplicate_rows`. A quarantined ICCID is kept exactly as given.
2. **Approve** (with a note) publishes the `ACCEPTED` rows through
   `POST /v1/sim-inventory/imports`'s own code: they arrive `INVENTORY` +
   `UNVERIFIED`, tagged with the `batch_reference`, and are reserved only once
   verified. An ICCID the brand already holds is left as it is (`already_held_rows`);
   one another tenant or brand has taken since staging is refused
   (`refused_other_tenant`, which counts both). The publication and the decision are
   one transaction. **Reject** (with a note) publishes nothing.
3. A batch is decided once. Re-staging the same file under the same reference
   returns the staged batch; nothing retires or releases stock.
4. **Brand scope.** A batch belongs to the brand that staged it. Reading it, its
   rows, approving or rejecting it with another brand's token, even of the same
   tenant, is `404 NOT_FOUND`, as for a batch that does not exist; a token without
   a brand is `400 BRAND_REQUIRED`. `batch_reference` is unique per tenant and brand.
5. **Size.** Up to 50,000 rows per batch. Publication writes them in chunks of
   5,000 in ascending ICCID order within the one transaction; no per-ICCID lock is
   taken (see "One holder per ICCID" below).

The rows are in ZoikoNex's own format. For MVNO-C, integration-ecosystem
`GET /v1/connectors/{id}/sftp/sim-batch` turns a SIM file into this body.
`provider_status` is kept as given and never interpreted; only `on_carrier_line`
quarantines.
Reconciling against the physical stock register is not built: no register exists
in ZoikoNex. Events: `ordering.sim_import_batch.staged.v1`, `.approved.v1`,
`.rejected.v1`.

**SIM cards sent to customers (closure item 27).** customer-account asks for a
parcel (`POST /v1/customer-records/{id}/shipments`, scope `platform:order:line-action`)
after the customer's identity check; the lists are `GET` on the same path and
`…/shipments/{id}`. The street address is never stored here, only its id and area.
Each move changes the SIM's custody in the same transaction (SENT = DISPATCHED,
DELIVERED = WITH_CUSTOMER, RETURNED, LOST) and publishes
`ordering.sim_shipment.{requested,sent,delivered,returned,lost,cancelled}.v1`. Only a
SIM checked with the carrier can be sent, and a SIM sent to one customer cannot be put
on another customer's line. Nothing is charged: every fee is off until it is signed.

**SIM custody (MVNO-C business flows sections 4 and 6).** Provider availability
does not prove the brand holds a SIM or may resell it, so physical custody is kept
apart from the provider and stock status: `UNRECORDED` (every SIM until its first
count), `IN_STOCK`, `DISPATCHED`, `WITH_CUSTOMER`, `RETURNED`, `LOST`, `QUARANTINED`,
`RETIRED`.

- Allowed moves: UNRECORDED to any state but RETURNED; IN_STOCK to DISPATCHED, QUARANTINED, LOST,
  RETIRED; DISPATCHED to WITH_CUSTOMER, RETURNED, LOST; WITH_CUSTOMER to RETURNED,
  LOST; RETURNED and LOST to QUARANTINED or RETIRED (a returned or found SIM is
  inspected before resale); QUARANTINED to IN_STOCK (only while the SIM is still
  `INVENTORY`) or RETIRED. RETIRED is final. An eSIM has no physical custody: only
  QUARANTINED or RETIRED.
- **Reservation:** never a RETURNED, LOST, QUARANTINED or RETIRED SIM. Unnamed
  stock is taken only from IN_STOCK or UNRECORDED; an ICCID the customer names may
  also be DISPATCHED or WITH_CUSTOMER (shipped, activated later).
- Every change needs a reason and the upload's reference (the stock count or
  intake it comes from), and is kept in `sim_custody_events` (append-only) with
  `ordering.sim_custody.changed.v1`.
- Custody is read and changed only within the token's brand; a token without a
  brand gets `400 BRAND_REQUIRED` on both custody routes. An ICCID is matched by its
  identity (spaces and dashes removed, upper-cased, as in "One holder per ICCID"),
  so `8901 2401-...` finds the SIM stored as `89012401...` and the reverse; the
  stored ICCID is never rewritten.

**Physical stock counts (issue #192).** A stock count is a **complete** count of
one location of one brand (there are no partial counts): the ICCIDs found there,
`counted_by`, `counted_at` and the control total `declared_total`. It is compared
with the brand's SIM records and custody when it is submitted, and the
differences are stored as findings. **Reconciliation is read-only:** it never
releases, reserves, retires or reassigns a SIM and never changes status,
provider verification, reservation or custody. A person corrects stock through
the existing workflows (custody changes, verification); a corrected count is a
new count with a new `count_reference`.

- Tenant and brand come from the token only (body fields and headers do not
  choose them). Without a brand every route answers `400 BRAND_REQUIRED`;
  another tenant's or brand's count is `404`, exactly like an unknown id.
- `location_code` is a stable code: trimmed and upper-cased, 1-100 printable
  ASCII characters. A SIM is at the location when `upper(btrim(custody_location))`
  equals the code; there is no separate location register.
- ICCIDs are strings and follow the SIM import's rule (18-22 digits; spaces and
  dashes allowed). Each line is `VALID` (first line of its ICCID), `DUPLICATE`
  (a later line of the same ICCID) or `INVALID`. They are matched to SIMs by
  ICCID identity, so `8901 2401-...` matches a SIM stored as `89012401...`.
- `declared_total` must equal the number of ICCIDs; `counted_at` may not be in
  the future. `Idempotency-Key` is required. The same `count_reference` with the
  same payload returns the stored count (`200`); with another payload it is
  `409 COUNT_REFERENCE_CONFLICT`.
- Reconciliation runs in one REPEATABLE READ snapshot without locking any SIM,
  so reservations are never blocked; findings record the SIM as observed then
  (`observed`: status, provider verification, custody state and location, SIM
  type, assigned, order id).
- Counts, lines and findings are immutable: the database refuses UPDATE, DELETE
  and TRUNCATE on all three tables. Event `ordering.sim_stock_count.reconciled.v1`
  carries ids, location, totals and finding totals, never an ICCID.

| Finding | Scope | Meaning |
|---|---|---|
| `INVALID_ICCID` | LOCATION | A line that is not an ICCID (as submitted, at most 64 characters) |
| `DUPLICATE_IN_COUNT` | LOCATION | An ICCID counted on more than one line (all its line numbers) |
| `COUNTED_NOT_REGISTERED` | LOCATION | Counted, but no SIM of this brand holds it. An ICCID held by another tenant or brand gives exactly this finding: the holder is never revealed |
| `COUNTED_CUSTODY_MISMATCH` | LOCATION | Counted SIM of the brand that is not a physical SIM `IN_STOCK` at this location (another location, UNRECORDED, LOST, RETIRED, DISPATCHED, an eSIM, …) |
| `REGISTERED_NOT_COUNTED` | LOCATION | Physical SIM `IN_STOCK` at this location (not deleted) that was not counted |
| `IN_STOCK_NOT_VERIFIED` | LOCATION | SIM `IN_STOCK` at this location whose provider verification is not `VERIFIED` |
| `LOST_OR_RETIRED_ASSIGNED` | BRAND | LOST or RETIRED SIM of the brand still `ASSIGNED`/`ACTIVATED` or linked to an order, provisioning record, customer, account or subscriber |

Activation `status`:

| `status` | Meaning | Terminal |
|---|---|:---:|
| `SIM_RESERVED` | Order, provisioning record and SIM reservation committed; activation not yet sent | – |
| `SUBMITTED` | Sent (or being sent) to the provider; awaiting authoritative evidence | – |
| `ACTIVE` | Confirmed by an authenticated provider callback matched by transaction and ICCID, or a subscriber lookup reading `ACTIVE`. Order `ACTIVE`, provisioning `ACTIVATED`, SIM `ACTIVATED` with MSISDN, customer and account | ✅ |
| `FAILED` | Refused before anything was sent, or rejected by the provider. Order and provisioning `FAILED`, SIM returned to stock | ✅ |
| `REQUIRES_ATTENTION` | No authoritative outcome within 45 minutes. The SIM stays reserved and the worker keeps checking; operations must reconcile it. Never re-sent | – |

Rules the implementation holds:

- **No activation before authorisation (Retail PSP Reference model).**
  `payment.provider` and `payment.authorization_reference` are required,
  `payment.amount_minor_units` must equal Σ `amount_minor_units × quantity`, and
  one authorisation backs one activation across all tenants (unique index;
  `409 PAYMENT_REFERENCE_REUSED`). Unknown fields are refused, so no
  browser-supplied "paid" flag is ever read. ZoikoNex records the reference; it
  **does not verify it with the retailer's PSP**, and trusts the tenant's machine
  credential for it.
- **Once only.** `external_order_reference` is unique per tenant and brand. The
  same body again returns the same activation; a different body is
  `409 EXTERNAL_REFERENCE_CONFLICT`. A repeat with the same `Idempotency-Key`
  replays the first response; the lost-response path is
  `GET /v1/order-activations?external_order_reference=…`. The provider is called
  with the provisioning id as Idempotency-Key, which is separate from the MVNO-C
  `partnerTransactionId` the adapter generates. Once the gateway has acknowledged
  a send, a later "not sent" reading is never acted on: the activation moves to
  `REQUIRES_ATTENTION` and is not re-sent.
- **HTTP 200 is not activation.** The provider's acceptance only moves the
  activation to `SUBMITTED`. An outcome that cannot be known is reconciled by
  status reads, never re-sent; the SIM stays reserved until it is known.
- **Atomic SIM reservation.** A SIM is taken with `FOR UPDATE SKIP LOCKED`, only
  from the brand's own `INVENTORY` stock that is provider-`VERIFIED` and carries
  no customer, account, subscriber, order or MSISDN association; two orders
  never get the same SIM, and an existing association is never overwritten. If none is free the whole order rolls back
  (`409 NO_SIM_AVAILABLE`) and nothing is written.
- **Plan mapping.** The product's registered route (§6.3) must be `API` and carry
  a `plan_reference` and `billing_reference`; both are immutable on the route.
- **Brand isolation.** Each brand has its own route, stock and IE credential.
- **One holder per ICCID** (migration 000011). The database holds each ICCID
  (spaces and dashes ignored, upper-cased) for exactly one SIM record, of one
  tenant and one brand, on every write path: batch publication,
  `POST /v1/sim-inventory/imports` and `POST /v1/sims`. An ICCID held by another
  tenant, or another brand of the tenant, is refused on import
  (`refused_held_by_another_tenant`, which does not say which) and on
  `POST /v1/sims` (`422`, "this ICCID is already registered"). Concurrent imports
  of one ICCID wait for each other; the second finds the first. Imports write in
  ascending ICCID order, so they never deadlock, and take no per-ICCID lock, so
  their size is not bounded by PostgreSQL's lock table.
- **SIM stock** is an import of an approved MVNO-C export: imported SIMs are
  `UNVERIFIED` and not reservable until each is recorded `VERIFIED` with an
  evidence reference. A SIM released after a provider rejection returns
  `UNVERIFIED`, so it is re-checked before reuse.

Errors (envelope §4): `400 INVALID_INPUT`/`INVALID_JSON`/`MISSING_IDEMPOTENCY_KEY`,
`409 IDEMPOTENCY_IN_PROGRESS`/`IDEMPOTENCY_OUTCOME_UNKNOWN`, `422 IDEMPOTENCY_KEY_REUSED`, `403 BRAND_REQUIRED`,
`403 MACHINE_CREDENTIAL_REQUIRED`, `404 NOT_FOUND`,
`409 EXTERNAL_REFERENCE_CONFLICT`, `409 PAYMENT_REFERENCE_REUSED`, `409 NO_SIM_AVAILABLE`,
`409 SIM_NOT_AVAILABLE`, `422 PAYMENT_NOT_AUTHORIZED`,
`422 PAYMENT_AMOUNT_MISMATCH`, `422 PLAN_MAPPING_INVALID`,
`422 CUSTOMER_ACCOUNT_NOT_OWNED`, `503 ACTIVATION_UNAVAILABLE`,
`503 OWNERSHIP_LOOKUP_UNAVAILABLE`, `422 PRODUCT_NOT_SELLABLE`,
`422 PRODUCT_NOT_IN_CATALOGUE`, `503 CATALOGUE_UNAVAILABLE` (§3.3),
`422 PRODUCT_NOT_ACTIVE` (§3.4), `422 PRODUCT_CARRIER_CODES_NOT_VERIFIED`,
`422 PROVIDER_MAPPING_MISMATCH`, `422 PROVIDER_BILLING_UNVERIFIABLE`,
`503 CARRIER_VERIFICATION_UNAVAILABLE` (§6.5), plus the §6.3
routing errors. A route whose plan or billing reference is `DXT0001` or
`DXT0002` is refused with `422 PLAN_MAPPING_INVALID`.
`failure_code` on a `FAILED` activation: `PROVIDER_REJECTED`,
`PLAN_MAPPING_INVALID`, `PROVIDER_REQUEST_INVALID`, `CARRIER_CODE_MISMATCH`
(§6.5).

Events (outbox): `ordering.order_activation.{accepted,submitted,activated,failed,attention_required}.v1`
(MSISDN as last four digits only), alongside the existing order, provisioning
and `sim.record.{assigned,activated,released}.v1` events.

### 6.5 Carrier-code verification for retail activations (issue #230)

A new retail activation is accepted only when the product's carrier codes are
verified, and it is sent only with those codes.

**At submission** (`POST /v1/order-activations`), after the payment and route
checks and **before anything is written**:

1. OMP reads `GET /v1/products/{product_id}/verified-carrier-codes` from Product
   Catalogue with **its own** per-brand machine credential
   (`ORDERING_CATALOGUE_CREDENTIALS_FILE`), never the caller's token. The
   catalogue answers only for a `VERIFIED` mapping whose stored `sellable` is
   true, and returns the carrier code, billing code, `mapping_verified_at` and
   the mapping fingerprint (version 1). An `EXEMPT_LEGACY` or `UNMAPPED` product
   has no verified codes, so **no new activation is accepted for it**.
2. OMP checks the answer is for this product and brand, complete, carries no
   `DXT0001`/`DXT0002`, and has a well-formed fingerprint.
3. OMP asks the Integration Ecosystem
   (`POST /v1/providers/provisioning/sims/activation-mapping/validate`, read-only:
   no Idempotency-Key, no claim, no provider call) whether the route's
   `plan_reference`/`billing_reference` resolve, through the IE's own adapter
   mappings, to exactly those codes.

The activation then stores the snapshot (`carrier_verification: VERIFIED`, the
expected provider plan and billing code, the fingerprint, and both verification
times; migration `000016`). The snapshot is immutable.

| Refusal (nothing written) | HTTP |
|---|---|
| The catalogue has no verified, sellable mapping for the product (or its answer is incomplete, for another product or brand, or carries `DXT0001`/`DXT0002`) | `422 PRODUCT_CARRIER_CODES_NOT_VERIFIED` |
| The IE's mappings resolve to different codes, or the route's references are not mapped | `422 PROVIDER_MAPPING_MISMATCH` |
| The provider's billing value is not product-specific, so it cannot be verified (Transatel today) | `422 PROVIDER_BILLING_UNVERIFIABLE` |
| No catalogue credential for the brand, catalogue or IE unreachable, an IE without the validate route, or an unexpected answer | `503 CARRIER_VERIFICATION_UNAVAILABLE` |

A resubmission of an existing activation (same `external_order_reference`)
returns it without checking again.

**At dispatch** the worker sends the stored codes as
`expected_provider_plan`/`expected_provider_billing_code`. The IE compares them
with what its adapter resolves at that moment, inside the adapter's build and
before any Idempotency-Key is claimed, and refuses a difference. The activation
then fails with `failure_code: CARRIER_CODE_MISMATCH`; nothing reached the
provider, so the SIM returns to verified stock. The worker never calls the
catalogue and never needs a caller's token. A `VERIFIED` activation whose
snapshot is incomplete, or an activation with no recognised
`carrier_verification`, fails the same way without calling the gateway.

**Grandfathered activations.** Activations that exist when migration `000016`
runs are marked `GRANDFATHERED` and complete as they were accepted: they are
sent without expected codes. Nothing new can be `GRANDFATHERED`.

**Transatel** fails closed: its billing value is connector-wide, not
per product, so every Transatel activation is refused
(`PROVIDER_BILLING_UNVERIFIABLE`) until a product-specific billing mapping
exists.

#### 6.5.1 Deployment (mandatory order)

Migration `000016` is **not expand-only**: its trigger refuses an activation
insert without a carrier snapshot, so an Order Management build from before
this change cannot create activations on it (the insert fails with
`order_activations insert without carrier snapshot: this Order Management
version predates migration 000016`, and the whole submission rolls back). Old
reads, updates and worker claims keep working and never touch the snapshot.

1. **Go/no-go audit (mandatory, production and staging).** Run the read-only
   queries below and record the results. Do not continue until the owners have
   accepted them: every product listed in (a) other than `VERIFIED` will refuse
   new activations, and every activation in (c) will be grandfathered.
2. Provision each brand's catalogue client and write both credential files
   (see *Client provisioning* below; currently blocked), and the IE's Vault
   secrets for every brand's SIM activation connector.
3. Reconcile the VM's Compose file once with the **Production Compose sync**
   workflow (`inspect`, then a DevOps-approved `apply`), so an approved record
   exists.
4. Let the CD pipeline deploy. It performs steps 4a–4f itself, in one locked
   session, and refuses to continue when a check fails (*Pipeline* below):
   - 4a. Product Catalogue and the IE move to the release first, and their routes
     and the IE's credential store are probed.
   - 4b. `server preflight` runs from the new OMP image.
   - 4c. **Every Order Management instance, API and worker is stopped and
     removed**, and the ordering database has no session left (Recreate, not
     rolling).
   - 4d. The migration attempt is recorded, then ordering migration `000016`
     runs.
   - 4e. Only the new Order Management build starts, and `server preflight`
     runs again inside it.
   - 4f. The release is recorded as approved.

Do not roll the catalogue or the IE back below these routes while this build
runs: new activations would be refused with `503`. The pipeline never does:
once 4d has started it rolls nothing back (see *Recovery*).

**Configuration** (production Compose file, OMP service):

| Variable | Value |
|---|---|
| `ORDERING_IDENTITY_TOKEN_URL` | `http://identity-tenancy:8080/oauth/v1/token` |
| `ORDERING_INTEGRATION_ECOSYSTEM_URL` | `http://integration-ecosystem:8097` |
| `CATALOGUE_URL` | `http://product-catalogue-commercial:8082` |
| `ORDERING_PROVIDER_CREDENTIALS_FILE` | `/run/secrets/ordering/provider-credentials.json` (provider-gateway clients) |
| `ORDERING_CATALOGUE_CREDENTIALS_FILE` | `/run/secrets/ordering/catalogue-credentials.json` (catalogue clients, a separate file) |
| `ORDERING_PREFLIGHT_EXCLUDED_BRANDS` | from `.env.production`; empty by default (below) |

Both files come from the read-only mount of `ORDERING_SECRETS_DIR` and must be
regular files with no group-write and no other access (`0600` or `0640`). A
`client_id` may not appear in both.

**Preflight** (`./server preflight`, exit 0 only when every check passes). It
never opens the ordering database, never activates anything, never sends an
Idempotency-Key, and prints no secret, token or client ID. It checks:

- every setting above is present, and the URLs are absolute `http(s)` with no
  credentials in them;
- both credential files load and do not share a client;
- the IE's `/health` reports `credential_store` up (Vault);
- for every brand in the provider credentials file: the provider client gets a
  token whose issuer, audience, tenant, brand and `integration:provider:invoke`
  scope are right; the IE's
  `GET /v1/providers/provisioning/sims/activation-readiness` reports the
  connector, adapter, code verification and Vault state (token, read
  permission, secret metadata) as ready; the brand has a catalogue credential
  whose token is a machine identity with exactly `catalogue:carrier_codes:read`;
  the catalogue's `verified-carrier-codes` route answers a random product with
  JSON `404`, a control path with a plain `404`, and the provider token with
  `403`; the IE's validate route answers dummy references with
  `UNMAPPED`/`MISMATCH`/`BILLING_UNVERIFIABLE`, a control path with `404`, and
  the catalogue token with `403`.

**Brand coverage.** A brand whose provider cannot support verified retail
activation fails the preflight unless the brand owner has excluded it in
`ORDERING_PREFLIGHT_EXCLUDED_BRANDS` as `tenant:brand:REASON`, where REASON is the
IE's answer: `ACTIVATION_UNSUPPORTED`, `CODE_VERIFICATION_UNSUPPORTED` or
`BILLING_CODE_UNVERIFIABLE` (Transatel). An entry fails as stale when the IE
reports something else (including `SUPPORTED`), or when the brand has no
provider credential. No exclusion is configured by default. A missing
connector or adapter, an undeclared verification capability, or a credential
store problem can never be excluded.

The running service reports `retail_activation` in `/health` as a soft check
(down = provider gateway or carrier verification not configured; the service
stays healthy).

**Pipeline** (`.github/workflows/deploy.yml`, `scripts/deploy/deploy.sh`). The
migration gate job only reads: the deployed release, any pending deployment,
the previous release's ordering schema range, and whether the target descends
from a pending target. The deploy job copies a bundle (scripts, the target and
previous Compose files, the manifest, the migration files) into
`~/backend/.deploy-incoming/<run>-<attempt>/` and runs `deploy.sh` in **one ssh
session**. Before anything else, that session takes an exclusive `flock` on
`~/backend/.deploy_state/lock`. It holds the lock until it exits, so migration
files, migrations, the Compose switch, containers and deployment state all
change under it. A second session waits up to 15 minutes, then fails without
changing anything. If `flock`, `sha256sum` or another required utility is
missing, the session refuses before any change. Phases:

| Phase | What happens | On failure |
|---|---|---|
| P0 | Recover a pending deployment (below) | refuse |
| P1, P2 | Compose v2 renders the target. The live file's render hash equals the approved hash, and the approved commit is the deployed release whose committed file has that hash | refuse; nothing changed |
| P3 | Write `pending` (`COMPOSE_SWITCHING`), back up the live file, replace it atomically, verify, set `ROLLING` | roll back |
| P4 | `compose config`; the OMP secrets directory and both files exist and are not loose | roll back |
| M | Migrations for every rolling service, then the schema gate. Break-glass covers only a rolling service below `requires_schema`. Ordering must be readable, clean and ≤ `ships_schema`, with no break-glass | roll back |
| D0–D2 | Pull. Catalogue and IE come up, then the probes and IE credential store run. Then the other services (not OMP) | roll back |
| G1 | `compose run … order-management-provisioning preflight` on the new image | roll back |
| D3, D4 | Stop and remove OMP; zero sessions on `ordering_db` | roll back |
| D5a | `migration_attempted=true`, `schema_before=<n>` written and read back | — |
| D5b, D6 | `ordering-migrate`; the version must equal `ships_schema` and be clean | stop; no rollback |
| D7, G2 | Start the new OMP. It must be healthy, have 0 restarts, mount the secrets read-only, and pass `preflight` inside the container | stop and remove the new OMP; no rollback |
| D8 | `COMPLETING`, write `approved`, `.deployed_sha` and the env file's `IMAGE_TAG`, move `pending` to `history/` | re-run completes it |

Image tags are passed per compose call. The env file is rewritten, atomically,
only at D8.

**Rollback (before D5a only).** The deploy restores the Compose file from its
validated backup and returns every service it moved to the previous release.
It restarts the previous OMP **only if** the ordering schema is clean and
within the previous release's `requires_schema..ships_schema`. Otherwise OMP
stays stopped, the pending record is kept, and every later deploy refuses until
an operator resolves it. Break-glass never overrides this.

**Deployment state** (`~/backend/.deploy_state/`, mode `700`, owned by the
deploy user; every file `KEY=VALUE` with allowlisted keys and values of
`[A-Za-z0-9._:-]`, written to a temp file, flushed, renamed, and read back):

| File | Content |
|---|---|
| `approved` | `commit`, `compose_hash` of the last completed release (or Compose sync) |
| `pending` | `run_id`, `attempt`, `target_sha`, `prev_sha`, `phase` (`COMPOSE_SWITCHING`, `ROLLING`, `COMPLETING`), `compose_from_hash`, `compose_to_hash`, `backup_name`, `backup_file_sha256`, `backup_state` (`NONE`, `COMPLETE`, `RESTORED`), `migration_attempted`, `schema_before`, `target_ships`, `prev_requires`, `prev_ships` |
| `history/<run>-<attempt>` | finished records with `outcome` (`completed`, `rolled_back`, `recovered`, `superseded`) |
| `backups/compose-<run>-<attempt>-<sha256>.yml` | Compose files saved before a switch, mode `600` |
| `releases/compose-<sha>.yml` | committed Compose files staged by Compose sync |

A backup is used only if its name matches that pattern, it is a regular file
(not a link) in `backups/`, it is owned by the deploy user with mode `600`, its
SHA-256 equals `backup_file_sha256`, and it renders to `compose_from_hash`.
The Compose hash is the SHA-256 of `docker compose config --no-interpolate
--no-path-resolution --no-env-resolution --format json`. It ignores comments
and does not depend on where the file sits.

**Recovery** (automatic, at the next deploy, under the lock):

| Pending state | Action |
|---|---|
| `COMPLETING` | Verify the live file has the target hash, ordering is at the target's `ships_schema` and clean, and OMP runs the target image, is healthy and passes `preflight`. Then redo D8. If the gate had read an older release, the run then stops and asks for a re-run. |
| `migration_attempted=false`, live hash = approved | Nothing to restore. Remove the run's temp files, return services to the previous release, and restart the previous OMP if it is missing and the schema allows. Then continue. |
| `migration_attempted=false`, live hash = target, valid backup | Restore the backup, then as above |
| `migration_attempted=false`, backup invalid or missing, or live hash anything else | refuse |
| `migration_attempted=true` | **Resume.** The target must be the pending target. A descendant is accepted only if the gate verified the ancestry, its Compose hash is the same and its `ships_schema` covers the database. The live hash must be the target's. Ordering must be clean and within `schema_before..target_ships`. Any OMP container must be the target's. The deploy then continues from D0 and migrates only if needed. It never rolls back while resuming. A failure stops and removes the new OMP and keeps the record. |

A dirty ordering schema is never resumed: repair it by hand (with the lock
held), then re-run the deploy.

**Manual operations on the VM** must hold the same lock, e.g.
`flock -w 60 ~/backend/.deploy_state/lock docker compose … ps`. Never edit
`docker-compose.production.yml` on the VM. A drifted file stops every deploy.
Use the **Production Compose sync** workflow (`.github/workflows/compose-sync.yml`,
`scripts/deploy/compose_sync.sh`; same concurrency group and lock, and it
refuses while a deployment is pending):

- `inspect` (read-only) reports the live hash, the hash of the file committed
  at the deployed release, and the approved record.
- `apply` (environment `production-compose-sync`, DevOps reviewers) needs
  `expected_original_hash` = the live hash `inspect` reported. It backs up the
  live file, replaces it atomically with the committed one, verifies it, and
  writes `approved`. If it is interrupted before `approved` is written, the
  deploy refuses on drift: run `inspect` and `apply` again.
- `restore-approved` (same approval) puts back the file the approved record
  names, from `releases/` or an intact backup.

**Audit queries (read-only).**

```sql
-- (a) Product Catalogue (catalogue_db): carrier mapping state of every product.
SELECT tenant_id, brand_id, product_id, internal_sku, status,
       carrier_mapping_state, sellable, mapping_verified_at
  FROM catalogue.products
 WHERE deleted_at IS NULL
 ORDER BY tenant_id, brand_id, carrier_mapping_state, product_id;

-- (b) Order Management: API routes that new activations would use.
SELECT tenant_id, brand_id, product_id, plan_reference, billing_reference
  FROM ordering.product_fulfilment_routes
 WHERE fulfilment_route = 'API' AND status = 'ACTIVE' AND deleted_at IS NULL
 ORDER BY tenant_id, brand_id, product_id;

-- (c) Order Management: activations that will be GRANDFATHERED, by status.
--     ACTIVE and FAILED are terminal; the others are still in flight.
SELECT tenant_id, brand_id, status, count(*)
  FROM ordering.order_activations
 GROUP BY tenant_id, brand_id, status
 ORDER BY tenant_id, brand_id, status;
```

After step 6, `SELECT carrier_verification, status, count(*) FROM
ordering.order_activations GROUP BY 1, 2` must show only `GRANDFATHERED` for
rows that existed before, and `VERIFIED` for every new one.

**Rollback.** The `000016` down migration refuses (`restrict_violation`) while
any `VERIFIED` activation exists, in any status, because dropping the columns
would destroy that evidence. No archival mechanism exists; after the first
`VERIFIED` activation, recovery is a roll-forward fix. Before that, the down
migration removes the columns and keeps every row.

#### 6.5.2 Client provisioning: deployment blocker

Each brand needs a service account and an OAuth client whose
`allowed_scopes` is exactly `["catalogue:carrier_codes:read"]` (the token's
roles are the client's scopes). Identity-tenancy creates service accounts and
OAuth clients only through its MachineIdentity gRPC service
(`CreateServiceAccount`, `RegisterOAuthClient`); there is no HTTP route, and no
RPC changes an existing client's scopes, so the provider-gateway client cannot
be reused or widened.

That gRPC service listens on `127.0.0.1:50051` inside the identity-tenancy
container and is deliberately unreachable (identity-tenancy
`API.INTEGRATION.md`, *gRPC containment*). The runtime image has no gRPC client.
**There is currently no verified, approved procedure for registering these
clients.** Publishing 50051, setting a non-loopback `GRPC_ADDR`, adding a gRPC
tool to the image, or attaching to the container's network namespace are not
acceptable workarounds; any interim procedure needs Security approval. Until
one exists, no brand has a catalogue credential and every new retail activation
is refused with `503 CARRIER_VERIFICATION_UNAVAILABLE`.

### 6.6 Lines live before ZoikoNex (issue #193)

A line that was live at the carrier before ZoikoNex is **recorded as it is**.
The carrier is only read; no order, payment, charge or customer message is made.

1. Read the newest daily line report: `GET /v1/connectors/{id}/sftp/lines` on the
   Integration Ecosystem, and post its answer unchanged to `POST /v1/line-adoptions`.
2. Call `check` until `to_check` is 0. Each call reads up to 12 lines at the carrier.
3. Say whose each line is (`account_id`), and answer every exception.
4. Adopt. All ready lines are recorded at once, or none.
5. Stage the next report: recorded lines must come back as `ALREADY_HELD`.

| Method & Path | Scope | Idempotency-Key? | Body | Success |
|---|---|:---:|---|---|
| `POST /v1/line-adoptions` | `order:sim-inventory` + `customer:record:back-office` | ✅ | `{source_account, line_report{path, report_date, sha256}, lines[{msisdn, iccid, state, billing_code, bundle_id, activation_date}]}` (1-5000) | `201` batch with `lines[]`. The same report again gives the batch under review; a newer one replaces it and keeps owners and answers · `409` older than 2 days, or older than the last one |
| `GET /v1/line-adoptions` | same | – | – | `200 {data[batch]}` newest first, without lines (`to_check` is not worked out) |
| `GET /v1/line-adoptions/{id}` | same | – | – | `200` batch with `lines[]` / `404` |
| `POST /v1/line-adoptions/{id}/check` | same | – | `{row_id?}` (one line again) | `200` batch · `502 CARRIER_READ_REFUSED` · `503 CARRIER_NOT_READ`, `NOT_CONFIGURED` |
| `POST /v1/line-adoptions/{id}/lines` | same | ✅ | `{row_ids[], account_id?, product_id?, sim_type?, answer?}` | `200` batch · `404 ACCOUNT_NOT_FOUND`, also for another brand's account |
| `POST /v1/line-adoptions/{id}/adopt` | same | ✅ | `{version, note}` | `200` batch ADOPTED; each recorded line has its `sim_id` · `409` open exceptions, a report older than 2 days, a line last read more than 24 hours ago, or `VERSION_CONFLICT` |
| `POST /v1/line-adoptions/{id}/reject` | same | ✅ | `{version, note}` | `200` batch REJECTED; nothing recorded |
| `POST /v1/line-adoptions/{id}/undo` | same | ✅ | `{version, note}` | `200` batch UNDONE · `409` a line was changed since, or has a plan in billing · `503 BILLING_NOT_READ` (the caller also needs billing access) |

Every line has one `outcome`, and `adopt_active + adopt_suspended + already_held +
deactivated + exceptions = total_lines` is held by the database. Reasons for an
exception: `INVALID_SIM_NUMBER`, `INVALID_PHONE_NUMBER`, `REPEATED_ON_REPORT`,
`HELD_BY_ANOTHER_TENANT`, `HELD_BY_ANOTHER_BRAND`, `SIM_IN_USE`,
`NUMBER_ON_ANOTHER_LINE`, `STATE_DIFFERS_FROM_OURS`, `UNKNOWN_STATE`, `NOT_CHECKED`,
`NOT_FOUND_AT_CARRIER`, `CARRIER_RECORD_DIFFERS`, `PLAN_NOT_REGISTERED`,
`PLAN_NOT_CHOSEN`, `SIM_TYPE_UNKNOWN`, `NO_OWNER`. An answer counts only for the
reason it was given for.

- The plan is the carrier's own, read per line and matched to
  `ordering.product_fulfilment_routes`; the report's bundle is never used for it.
- While the brand's carrier connection is in UAT on production, only registered test
  subscribers can be read, so existing lines stay `NOT_CHECKED` until it goes live.
- An adopted line behaves like any other: it is on the customer page, takes line
  changes, and is in `GET /v1/order-activations/active` with its `adopted_line_id`.
- Billing starts separately: `POST /v1/subscriptions` on billing-invoice with
  `line_reference` = the line's `sim_id` and `first_bill_on`.
- Events: `ordering.line_adoption.staged|adopted|rejected|undone.v1` and, per line,
  `ordering.line.adopted.v1`, `ordering.line.adoption_undone.v1`. They are not
  activations: no consumer may charge or write to the customer because of them.
- `BILLING_URL` (default `http://billing-invoice:8092`) is asked before an undo.

`GET /v1/order-month?brand_id=&from=&to=` gives a platform service with scope
`platform:order:figures` the same answer as `GET /v1/order-figures`; `X-Tenant-ID` names the tenant.

#### Internal lines

Lines the company group uses itself. They are customers' lines in every other way:
same customer page, same line changes.

| Method & Path | Scope | Idempotency-Key? | Body | Success |
|---|---|:---:|---|---|
| `GET /v1/line-allocations` | as above | – | – | `200 {data[{sim_id, msisdn, iccid, status, customer_id, account_id, plan_reference, use_code, company, cost_center, assigned_user, reason, updated_by, updated_at}]}` |
| `POST /v1/line-allocations` | as above | ✅ | `{sim_ids[] (1-500), use_code?, company?, cost_center?, assigned_user?, reason}`, or `{sim_ids[], remove: true, reason}` | `200`, the list as it is now. A field left out keeps its value · `404 LINE_NOT_FOUND` when one is not a live line of the brand; then none is changed |

- `use_code`: `INT-CORP`, `INT-EXEC`, `INT-STAFF`, `INT-BRAND`, `INT-SUPPORT`, `INT-QA`,
  `INT-DEV`, `INT-DEMO`, or `INT-UNASSIGNED` (used when none is given).
- Each change writes evidence and `ordering.line_allocation.changed.v1`
  `{sim_id, internal, use_code, changed_by, changed_at}`. The assigned user's name is in neither.
- billing-invoice follows the event: it holds the line's bills and leaves it out of the
  customer figures. `GET /v1/order-figures` leaves it out too.
- The mark moves with the line to a new SIM, and ends when the adoption is undone.

#### Daily usage reading (issue #114)

Once a day, just after midnight UTC, each `ACTIVATED` line with a number is read at the
carrier (read only, two lines a second at most) and `ordering.line.usage_read.v1`
`{sim_id, internal, read_at, buckets[]}` is published, without the number. It uses the
provider gateway settings above; a brand without a gateway credential is not read.

- A line that cannot be read waits for the next day; the carrier's count then holds both days.
- After 3 failures in a row the brand is left alone until the next hour, with the log alert
  `LINE_USAGE_NOT_READ`.

## 7. Saga / orchestration

Order fulfilment crosses domains (catalog → order → provision → activate). Each
state change emits a domain event via the transactional outbox. Order state is
written by three paths, none of which uses Temporal:

| Path | Drives |
|---|---|
| Order lifecycle API (§6, `PATCH /v1/orders/{id}`) | The generic VALIDATE → CONFIRM → … transitions |
| Manual fulfilment queue (§6.2) | Order and provisioning transitions for manually fulfilled products |
| Retail order activation (§6.4) | Its own saga: SIM reservation, provider call, confirmation worker and recovery |

**Temporal `OrderFulfilmentSaga` is not hosted (issue #113).** The workflow in
`internal/workflow/` is a definition only: its activities and compensations
hold no order, provisioning, payment or activation dependency. Each one fails
with the non-retryable error type `ORDER_SAGA_ACTIVITY_NOT_IMPLEMENTED` instead
of reporting work it did not do, and the server does not register the workflow
or its activities while `workflow.Ready()` returns an error. A workflow started
by hand on `ORDER_TASK_QUEUE` therefore stays pending (no worker polls it)
rather than reporting an order fulfilled. `TEMPORAL_HOSTPORT` and
`TEMPORAL_TASK_QUEUE` are read but unused until the saga is hosted. The
`workflow_id` stored on an order is a reserved identifier; no workflow runs
under it. Hosting the saga requires real activities with durable idempotency
that do not duplicate the three paths above.

**Outbox relay.** Events are published under the name the domain gives them
(`domain.entity.action.vN`, e.g. `ordering.order_item.created.v1`); an event
whose name is not in that form is refused when it is written, so the state
change it belongs to is rolled back rather than published under a guessed name.
A relay claims a batch (`PUBLISHING`) in its own transaction, so concurrent
relays never take the same event; a claim not settled within 5 minutes (the
relay stopped) is taken again. A failed publish is retried with exponential
backoff (capped at 5 minutes) and parked as `FAILED` after 20 attempts.
Delivery is at least once: consumers dedupe on `event_id`.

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
