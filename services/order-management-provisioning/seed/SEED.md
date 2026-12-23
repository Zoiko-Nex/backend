# order-management-provisioning — Seed Data & Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Seeds the order fulfilment graph (Order → OrderItem → Provisioning → SIM) for the
Acme tenant, aligned with the identity-tenancy, customer-account and
product-catalogue seeds so the cross-service story is consistent. All IDs fixed.

> **Auth model.** Verifies RS256 JWTs minted by identity-tenancy against its JWKS;
> tenant/brand come from the verified claims (never a header). Start with
> `IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`.

---

## 1. How to apply

```bash
cd services/order-management-provisioning

# Dedicated migrations table on the shared dev DB (avoids colliding with other
# services' golang-migrate version state).
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=ordering_schema_migrations" up

go run ./seed                       # pgx runner, no psql needed
# or: psql "$POSTGRES_DSN" -f seed/seed.sql
```

Run end-to-end:

```bash
( cd ../identity-tenancy && go run ./cmd/server & )                       # :8080
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &  # :8083
bash ./scripts/smoke_test.sh
```

---

## 2. Connection & auth

| | |
|---|---|
| REST base URL (dev) | `http://localhost:8083` |
| Token issuer | identity-tenancy `http://localhost:8080` |
| Auth | `Authorization: Bearer <token>` (every route except `/health`) |
| Tenant | bound to the JWT — no `X-Tenant-ID` header |

Dev token:
```bash
curl -s -X POST http://localhost:8080/oauth/v1/token -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
```
Resolves tenant `1a2b3c4d-…`, brand `9f8e7d6c-…`.

---

## 3. Seeded data

Cross-service references: customer `cc000001-0000-4000-8000-000000000001`,
account `ac000001-0000-4000-8000-000000000001`, product `b0000001-0000-4000-8000-000000000001`.

### Orders (Class B)
| Order | ID | Type | Status | Use |
|---|---|---|---|---|
| New service (provisioned) | `d0000001-0000-4000-8000-000000000001` | `NEW_SERVICE` | `ACTIVE` | Happy-path reads |
| Add-on (fresh) | `d0000002-0000-4000-8000-000000000002` | `ADD_ON` | `PENDING` | Lifecycle: VALIDATE→CONFIRM→START_PROVISIONING→ACTIVATE |

Order lifecycle: `PENDING → VALIDATING → CONFIRMED → PROVISIONING → ACTIVE → COMPLETED`; `FAILED`/`CANCELLED` are saga-compensation terminals. Actions: `VALIDATE`, `CONFIRM`, `START_PROVISIONING`, `ACTIVATE`, `COMPLETE`, `FAIL`, `CANCEL`.

### Order Items (exact money — minor units)
| Item | ID | Order | Qty | Amount |
|---|---|---|---|---|
| Prepaid 5GB | `17e30001-…0001` | active | 1 | `2000` = $20.00 USD |
| Prepaid 5GB ×2 | `17e30002-…0002` | pending | 2 | `4000` = $40.00 USD |

### Provisioning Records (Class B)
| Record | ID | Order | Status |
|---|---|---|---|
| Activated | `b9000001-0000-4000-8000-000000000001` | active | `ACTIVATED` |
| Pending | `b9000002-0000-4000-8000-000000000002` | pending | `PENDING` (lifecycle: START→ACTIVATE) |

Provisioning lifecycle: `PENDING → IN_PROGRESS → ACTIVATED → SUSPENDED ⇄ ACTIVATED → DEACTIVATED`; `FAILED` terminal. Actions: `START`, `ACTIVATE`, `SUSPEND`, `REACTIVATE`, `DEACTIVATE`, `FAIL`.

### SIM Records (Class B)
| SIM | ID | Type | Status |
|---|---|---|---|
| Physical (bound) | `5111d001-0000-4000-8000-000000000001` | `PHYSICAL` | `ACTIVATED` |
| eSIM (inventory) | `5111d002-0000-4000-8000-000000000002` | `ESIM` | `INVENTORY` (lifecycle: ASSIGN→ACTIVATE) |

SIM lifecycle: `INVENTORY → ASSIGNED → ACTIVATED → SUSPENDED ⇄ ACTIVATED → TERMINATED`; `REPLACED` terminal. Actions: `ASSIGN`, `ACTIVATE`, `SUSPEND`, `REACTIVATE`, `TERMINATE`, `REPLACE`.

---

## 4. Endpoint reference

All require `Authorization: Bearer <token>`.

| Method & Path | Body | Success |
|---|---|---|
| `GET /health` | – | 200 (public) |
| `POST /v1/orders` | `{customer_id, account_id, order_type, catalog_version_id, currency_code, subscriber_id?, policy_version_id?, country_code?, jurisdiction_code?}` | 201 |
| `GET /v1/orders/{id}` | – | 200 / 404 |
| `PATCH /v1/orders/{id}` | `{action, reason?}` | 200 / 422 |
| `POST /v1/orders/{id}/items` | `{product_id, catalog_version_id, quantity, amount_minor_units, currency_code, offer_id?}` | 201 |
| `GET /v1/orders/{id}/items` | – | 200 |
| `GET /v1/accounts/{id}/orders` | – | 200 |
| `GET /v1/customers/{id}/orders` | – | 200 |
| `POST /v1/provisioning` | `{order_id, customer_id, account_id, product_id, service_type, subscriber_id?, network_identity?, jurisdiction_code?}` | 201 |
| `GET /v1/provisioning/{id}` | – | 200 / 404 |
| `PATCH /v1/provisioning/{id}` | `{action, provider_ref?, network_identity?, reason?}` | 200 / 422 |
| `POST /v1/sims` | `{iccid, sim_type, eid?, imsi?, msisdn?, jurisdiction_code?}` | 201 |
| `GET /v1/sims/{id}` | – | 200 / 404 |
| `PATCH /v1/sims/{id}` | `{action, customer_id?, account_id?, subscriber_id?, order_id?, msisdn?, reason?}` | 200 / 422 |
| `GET /v1/customers/{id}/sims` | – | 200 |

### Enum values
- `order_type`: `NEW_SERVICE`, `ADD_ON`, `UPGRADE`, `DOWNGRADE`, `CANCELLATION`, `PORT_IN`, `PORT_OUT`, `SIM_REPLACEMENT`, `ESIM_ACTIVATION`, `RENEWAL`
- `sim_type`: `PHYSICAL`, `ESIM`

---

## 5. Saga note (ZN-ADR P1-5)

Every order state change emits a domain event (`ordering.order.*.v1`) through the
transactional outbox. `internal/workflow/` defines the Temporal
`OrderFulfilmentSaga` (order→provision→activate with compensating Fail/Cancel),
but its activities are not implemented: each fails with
`ORDER_SAGA_ACTIVITY_NOT_IMPLEMENTED` and the server does not host the workflow
(issue #113; see API.INTEGRATION.md §7).

---

## 6. ⚠️ Production note

Dev/test data only. Real orders flow through the API (order lifecycle, manual
fulfilment queue and retail order activation), not through Temporal.
