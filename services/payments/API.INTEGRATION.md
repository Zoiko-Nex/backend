# payments — Frontend API Integration Guide

The Payments domain for ZoikoNex (Domain 10). It owns payment **intents**,
authorization, capture, refund, settlement, chargeback, and webhook
reconciliation. Billing asks this service to take money against an invoice; this
service drives the rail and records the immutable result. For seeded data and
bodies see [`seed/SEED.md`](seed/SEED.md).

Invariants:
- **Auth via identity-tenancy.** Bearer JWT; tenant/brand from the token, never a
  header. `/health` and `/v1/webhooks/*` are public.
- **PCI boundary.** Only tokenised method references are stored
  (`payment_method_token`). Raw card data is **never** accepted or stored.
- **Class A after capture.** A payment intent is immutable once `CAPTURED`; the
  only legal forward moves are `SETTLED` and `REFUNDED`, recorded through
  governed workflows — never an edit.
- **Exact money (ZN-ADR-011).** Amounts are integer minor units; no floats.
- **Idempotent mutations.** Create-intent and create-refund are idempotent on
  the `Idempotency-Key`. Webhooks dedup on `provider_event_id`.
- **Provider boundary.** This service never calls Stripe/Adyen/MoMo directly; it
  crosses the Integration & Ecosystem adapter. That adapter is not built yet,
  and there is no simulated gateway: until the adapter is configured, authorise,
  capture and refund are refused with `503 PAYMENT_GATEWAY_NOT_CONFIGURED` and
  no payment state changes. A refused refund stores nothing, so a retry with
  the same key works once a provider is configured. Creating an intent and
  reading payments still work.
- **Refunds are reserved before the provider is called.** The refund is
  recorded `PENDING` while the payment intent is locked, so its amount counts
  against what is left to refund and concurrent refunds cannot exceed the
  captured amount. If the provider call fails (`502 PROVIDER_TIMEOUT`) the
  provider may still have refunded, so the refund stays `PENDING` and keeps its
  amount reserved; retry with the **same** `Idempotency-Key` and it is resumed
  under the same provider idempotency key, never refunded twice. A provider
  answer that neither accepts nor declines the refund is treated the same way:
  it is never recorded as `FAILED` automatically.
- **One provider call per refund at a time.** While one request is sending a
  refund to the provider, another request for it gets
  `409 REFUND_IN_PROGRESS` (retryable) and sends nothing; retry with the same
  key to read the outcome. A refund whose request was cut off by a process stop
  answers `409 IDEMPOTENCY_OUTCOME_UNKNOWN` on that key and stays `PENDING`
  until it is reconciled; it is not resent automatically.
- **Legacy simulated records.** Payments and refunds carry `simulated`
  (boolean). It is `true` only on records created while the (now removed)
  simulated gateway was running, so no real money moved for them. The same
  field is on the `payment.*` and `payment.refund.completed.v1` events. Treat a
  simulated payment as test data, never as collected revenue.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8096` |
| gRPC (dev) | `localhost:50066` |
| Token issuer | identity-tenancy `http://localhost:8080` |

## 1a. Configuration — environment variables

See [`.env.example`](.env.example) for the full annotated file. `POSTGRES_DSN`
is the only variable with no safe default — the service refuses to boot
without it (fails closed rather than falling back to an insecure localhost
DSN).

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `GRPC_ADDR` | No | `:50066` | Internal gRPC listen address |
| `HTTP_ADDR` | No | `:8096` | REST listen address |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list |
| `POSTGRES_DSN` | **Yes** | — | This service's Postgres DSN; empty fails `Validate()` at boot |
| `REDIS_ADDR` | No | `localhost:6379` | Redis address (cache / idempotency-key store) |
| `REDIS_PASSWORD` | No | *(empty)* | Redis auth password |
| `IDENTITY_JWKS_URL` | Effectively yes | *(empty)* | JWKS endpoint on identity-tenancy for verifying inbound JWTs; empty fails closed unless `ALLOW_DEV_JWT=true` |
| `JWT_EXPECTED_ISSUER` | No | *(empty)* | Optional `iss` claim check; empty skips the check |
| `JWT_EXPECTED_AUDIENCE` | No | *(empty)* | Optional `aud` claim check; empty skips the check |
| `ALLOW_DEV_JWT` | No | `false` | **Dev only.** Allows a self-trusted RSA key when `IDENTITY_JWKS_URL` is empty. Never `true` outside local dev — auth bypass. |
| `WEBHOOK_SIGNING_SECRET` | Effectively yes | *(empty)* | HMAC-SHA256 secret verifying `X-ZoikoNex-Signature` on provider webhooks |
| `PAYMENTS_LEGACY_WEBHOOK` | No | `false` | Re-enables the superseded `POST /v1/webhooks/{provider}` route, which answers `410 ROUTE_SUPERSEDED` by default. Use only while migrating a sender to the integration-ecosystem inbound gateway (`POST /v1/webhooks/inbound/{connection_id}`). Not a supported production configuration. |
| `PROVIDER_GATEWAY_GRPC_ADDR` | Not yet | *(empty)* | gRPC address of the integration-ecosystem adapter fronting Stripe/Adyen/MoMo (PCI boundary — this service never talks to a rail directly). The adapter is not implemented yet; setting this only logs an error and payments are still refused. |
| `APP_ENV` | Yes in prod | *(empty)* | Set to `production` in production. Enables production-only guards. |
| `PAYMENTS_ALLOW_SIMULATED_GATEWAY` | Removed | — | The simulated gateway was removed (backend #107). If still set to `true`, the service logs a warning; with `APP_ENV=production` it refuses to start so a stale config is caught. |
| `EVIDENCE_LEDGER_GRPC_ADDR` | **Yes in production** | *(none)* | gRPC address of evidence-ledger for evidence anchoring. Unset: the service starts and logs an error, but every capture, refund and settlement is refused, because none may complete without a real `evidence_id` (backend #215). Set it in every deployed environment |
| `KAFKA_BROKERS` | No | *(empty)* | Comma-separated broker list the outbox poller publishes to |
| `OUTBOX_POLL_INTERVAL` | No | `5s` | Outbox poller sweep interval |
| `OUTBOX_BATCH_SIZE` | No | `100` | Max events relayed per poll cycle |

## 2. Auth — federated

Verifies RS256 JWTs against identity-tenancy's JWKS (`IDENTITY_JWKS_URL` on the
backend). Mint a dev token:

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → Bearer against :8096
```
Tenant is bound to the token. **No `X-Tenant-Id` header.** Authenticated routes
also require the `payments` scope (or a tenant/platform admin role) — enforced by
`RequireScope("payments")`, consistent with the other ZoikoNex services.

**Customers' records (closure item 12).** Reading payment intents with their events, refunds and settlements (not the dashboard totals) also needs the permission `customer:record:back-office`; tenant admins have it, and a service's own token passes. Everyone else gets 403 `IDENTITY_CHECK_NEEDED`: support staff check the customer's identity and use the customer page (customer-account). Every view by a person is logged as `customer.records.viewed`.

## 3. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```

| HTTP | Code | Meaning |
|---|---|---|
| 400 | `INVALID_INPUT` | Bad/missing field, bad rail, malformed JSON |
| 401 | `UNAUTHORIZED` | Token missing/expired/invalid, or bad webhook signature |
| 403 | `UNAUTHORIZED` | Authenticated but missing the `payments` scope/role |
| 404 | `NOT_FOUND` | Payment intent / refund / settlement not found |
| 409 | `STATE_CONFLICT` | Illegal lifecycle transition |
| 409 | `CONCURRENCY_CONFLICT` | Optimistic lock mismatch (retryable) |
| 409 | `REFUND_FROM_BILL` | This payment paid a bill: refund it from the bill, in billing-invoice, under the tenant's refund policy |
| 409 | `REFUND_IN_PROGRESS` | Another request is sending this refund to the provider (retryable, same key) |
| 409 | `IDEMPOTENCY_IN_PROGRESS` | The first request with this `Idempotency-Key` has not finished |
| 409 | `IDEMPOTENCY_OUTCOME_UNKNOWN` | The first request with this key never finished (its process stopped) and may have taken effect. Read the resource's state before retrying with a new key |
| 422 | `IDEMPOTENCY_KEY_REUSED` | The `Idempotency-Key` was already used with a different request |
| 422 | `UNPROCESSABLE` | Currency mismatch, or refund exceeds captured amount |
| 502 | `PROVIDER_TIMEOUT` | Provider/adapter unavailable (retryable) |
| 503 | `PAYMENT_GATEWAY_NOT_CONFIGURED` | No real payment provider is connected; authorise/capture/refund refused (`retryable: false`) |
| 500 | `INTERNAL_ERROR` | Transient (`retryable: true`) |

## 4. Payment intent lifecycle

```
CREATED ──authorise──▶ AUTHORISED ──capture──▶ CAPTURED ──settle──▶ SETTLED
   │                       │                       │                   │
   ├──void──▶ VOIDED ◀─────┤                       └────refund────▶ REFUNDED
   └──fail──▶ FAILED ◀─────┘                       (full refund only)
```

Async rails (`ACH`, `DIRECT_DEBIT`, `MOBILE_MONEY`, `WIRE`) stay `CREATED` after
`authorise` until the provider confirms via webhook.

## 5. Endpoints

### Payment intents
| Method | Path | Notes |
|---|---|---|
| `POST` | `/v1/payment-intents` | Create. `Idempotency-Key` header (mandatory for replay safety). |
| `GET` | `/v1/payment-intents` | List. Filters: `account_id`, `status`. Cursor pagination: `cursor`, `page_size`. |
| `GET` | `/v1/customer-records/payments?account_id=` | As the list, for one account. **Service only**, scope `platform:payments:customer-record`, tenant in `X-Tenant-ID`. |
| `GET` | `/v1/payment-intents/dashboard` | Counts by status. |
| `GET` | `/v1/payment-intents/{id}` | Fetch one. |
| `POST` | `/v1/payment-intents/{id}/authorise` | `CREATED → AUTHORISED` (idempotent). |
| `POST` | `/v1/payment-intents/{id}/capture` | `AUTHORISED → CAPTURED` (idempotent; stamps evidence). |
| `POST` | `/v1/payment-intents/{id}/void` | `CREATED/AUTHORISED → VOIDED`. Body: `{ "reason": "…" }`. |
| `GET` | `/v1/payment-intents/{id}/events` | Append-only event log. |

### Refunds
| Method | Path | Notes |
|---|---|---|
| `POST` | `/v1/payment-intents/{id}/refunds` | Refund captured payment (full/partial); idempotent on `idempotency_key`. |
| `POST` | `/v1/payment-intents/{id}/bill-refunds` | **Service only**: scope `platform:payments:bill-refund`, tenant in `X-Tenant-ID`. billing-invoice sends a refund it approved; needs `invoice_id`. No `Idempotency-Key` header: the body's `idempotency_key` answers the recorded outcome when sent again. |
| `GET` | `/v1/payment-intents/{id}/refunds` | List refunds for an intent. |
| `GET` | `/v1/refunds/{id}` | Fetch one. |

### Settlements
| Method | Path | Notes |
|---|---|---|
| `POST` | `/v1/payment-intents/{id}/settlements` | Record settlement; `CAPTURED → SETTLED`. Net = gross − fee. Cross-currency (settlement `currency_code` ≠ intent currency) requires `fx_rate_id` + `fx_rate_value` (ZN-ADR-011 §6). |
| `GET` | `/v1/payment-intents/{id}/settlements` | List settlements for an intent. |
| `GET` | `/v1/settlements/{id}` | Fetch one. |

### Webhooks (public, HMAC-signed)
| Method | Path | Notes |
|---|---|---|
| `POST` | `/v1/webhooks/{provider}` | Provider reconciliation. `X-ZoikoNex-Signature: sha256=<hmac>` over the raw body. Dedup on `provider_event_id`. |

## 6. Request examples

Create a card payment intent:
```bash
curl -X POST http://localhost:8096/v1/payment-intents \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H "Idempotency-Key: $(uuidgen)" \
  -d '{
    "invoice_id": "a9900001-0000-4000-8000-000000000001",
    "account_id": "acc00001-0000-4000-8000-000000000001",
    "customer_id": "c0570001-0000-4000-8000-000000000001",
    "payment_rail": "CARD",
    "provider_name": "STRIPE",
    "amount_minor_units": 10000,
    "currency_code": "USD",
    "payment_method_token": "pm_visa_4242"
  }'
```

Refund (partial):
```bash
curl -X POST http://localhost:8096/v1/payment-intents/pay00001-.../refunds \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{ "refund_amount_minor_units": 2500, "currency_code": "USD",
        "reason_code": "CUSTOMER_REQUEST", "idempotency_key": "rf-001" }'
```

Provider webhook (normalised by the integration connector):
```bash
curl -X POST http://localhost:8096/v1/webhooks/mtn_momo \
  -H "Content-Type: application/json" \
  -H "X-ZoikoNex-Signature: sha256=<hmac-of-body>" \
  -d '{ "tenant_id": "1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d",
        "provider_event_id": "evt_123", "kind": "AUTHORISED",
        "provider_payment_id": "sim_pay000030000",
        "amount_minor_units": 25000, "currency_code": "USD" }'
```

## 6a. Internal gRPC (`zoikonex.payments.v1.PaymentsService`)

For service-to-service callers (e.g. Billing). Contract:
[`proto/zoikonex/payments.proto`](../../proto/zoikonex/payments.proto); service
glue in [`internal/delivery/grpc/pb`](internal/delivery/grpc/pb). Tenant/brand/
correlation are read from request **metadata** (`x-tenant-id`, `x-brand-id`,
`x-correlation-id`), never the message body.

| RPC | Maps to |
|---|---|
| `CreatePaymentIntent` | open intent (idempotent on `idempotency_key`) |
| `GetPaymentIntent` | fetch |
| `AuthorisePayment` | CREATED → AUTHORISED |
| `CapturePayment` | AUTHORISED → CAPTURED |
| `VoidPayment` | CREATED/AUTHORISED → VOIDED |
| `RefundPayment` | refund a captured payment |
| `RecordSettlement` | CAPTURED → SETTLED |

## 7. Published events (Kafka, via transactional outbox)

| Event | When |
|---|---|
| `payment.intent.created.v1` | Intent opened |
| `payment.authorisation.succeeded.v1` | Authorised |
| `payment.capture.succeeded.v1` | Captured |
| `payment.payment.failed.v1` | Provider declined |
| `payment.intent.voided.v1` | Voided |
| `payment.settlement.recorded.v1` | Settled. Carries `invoice_id`, `invoice_amount_minor_units` (what the customer paid, before the provider fee), `invoice_currency_code` and `simulated`; billing-invoice reads it to mark the invoice paid |
| `payment.refund.completed.v1` | Refund accepted/completed; read `status`. Carries `invoice_id`, `idempotency_key` and `evidence_id`; billing-invoice reads it to record the refund on the bill |
| `payment.chargeback.recorded.v1` | Chargeback webhook received (dispute lifecycle owned by Dunning/Disputes) |

All events use the standard envelope (`event_name`, `event_id`, `occurred_at`,
`tenant_id`, `correlation_id`, `schema_version`, `payload`) and are written
inside the same transaction as the state change.

## 8. Smoke test

```bash
cd services/payments
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server   # terminal 1
./scripts/smoke_test.sh                                                      # terminal 2
```
