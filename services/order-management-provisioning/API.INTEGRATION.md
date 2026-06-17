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

## 2. Auth — federated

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

## 3. Error envelope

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

## 4. Lifecycles (why you get 422)

- **Order:** `PENDING → VALIDATING → CONFIRMED → PROVISIONING → ACTIVE → COMPLETED`;
  `FAILED`/`CANCELLED` are compensation terminals. Drive via PATCH `{action}`:
  `VALIDATE`, `CONFIRM`, `START_PROVISIONING`, `ACTIVATE`, `COMPLETE`, `FAIL`, `CANCEL`.
- **Provisioning:** `PENDING → IN_PROGRESS → ACTIVATED → SUSPENDED ⇄ ACTIVATED →
  DEACTIVATED`; `FAILED` terminal. Actions: `START`, `ACTIVATE`, `SUSPEND`,
  `REACTIVATE`, `DEACTIVATE`, `FAIL`.
- **SIM:** `INVENTORY → ASSIGNED → ACTIVATED → SUSPENDED ⇄ ACTIVATED → TERMINATED`;
  `REPLACED` terminal. Actions: `ASSIGN`, `ACTIVATE`, `SUSPEND`, `REACTIVATE`,
  `TERMINATE`, `REPLACE`.

## 5. Endpoint matrix

See [`seed/SEED.md`](seed/SEED.md) §4 for full bodies and enums. Summary: orders
(POST/GET/PATCH + items + by-account/by-customer lists), provisioning
(POST/GET/PATCH), SIMs (POST/GET/PATCH + by-customer list).

## 6. Saga / orchestration

Order fulfilment crosses domains (catalog → order → provision → activate). Each
state change emits a domain event via the transactional outbox; the Temporal
`OrderFulfilmentSaga` (`internal/workflow/`) coordinates the steps and compensates
on failure (no orphaned SIM, no phantom charge). The Temporal worker is not yet
wired into the server process.

## 7. Gotchas

1. **No `X-Tenant-ID` header** — tenant is bound to the JWT.
2. **Need identity-tenancy running** for any call — its JWKS verifies your token.
3. **Money is integer minor units** on order items — never a decimal.
4. **Lifecycle actions are order-sensitive** — a fresh order must be VALIDATEd
   before CONFIRM, etc.; out-of-order actions return 422.
5. **404 returns `code: NOT_FOUND`**; illegal transition returns 422 with
   `BUSINESS_RULE_VIOLATION`.

## 8. Smoke-test

```bash
cd services/order-management-provisioning
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```
