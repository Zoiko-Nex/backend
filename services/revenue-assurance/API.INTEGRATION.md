# revenue-assurance — Frontend API Integration Guide

Detects revenue leakage across the money trace (usage→rating→billing→payment→
settlement) via reconciliation runs, leakage cases and assurance rules (ZN-ADR
Domain 14). For seeded data and bodies see [`seed/SEED.md`](seed/SEED.md).

Scope (P1-9): Revenue Assurance detects **leakage**; Fraud detects **abuse** —
separate engines. This service is **read-only** against other domains and owns
only its own reconciliation results, leakage cases and rules.

Invariants:
- **Auth via identity-tenancy.** Bearer JWT; tenant/brand from the token, never a
  header. `/health` is public.
- **Exact money (ZN-ADR-011).** `leakage_amount_minor_units` integer minor units +
  ISO 4217 currency.
- **State machines.** Runs, cases and rules each have a lifecycle; illegal
  transitions return 409/422.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8087` |
| Token issuer | identity-tenancy `http://localhost:8080` |

## 2. Auth — federated

Verifies RS256 JWTs against identity-tenancy's JWKS (`IDENTITY_JWKS_URL` on the
backend). Mint a dev token:

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → Bearer against :8087
```
Tenant is bound to the token. **No `X-Tenant-Id` header.**

## 3. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```

| HTTP | Meaning |
|---|---|
| 400 | Bad/missing field, malformed JSON |
| 401 | Token missing/expired/invalid |
| 404 | Resource doesn't exist |
| 409 / 422 | Illegal lifecycle transition |
| 500 | Transient (`retryable:true`) |

## 4. Lifecycles (why you get 409/422)

- **Reconciliation run:** `RUNNING → COMPLETED / FAILED / PARTIAL`.
- **Leakage case:** `OPEN → UNDER_INVESTIGATION → RESOLVED / WRITTEN_OFF /
  FALSE_POSITIVE`.
- **Assurance rule:** `DRAFT → ACTIVE → DISABLED → ARCHIVED`.

## 5. Endpoint matrix

See [`seed/SEED.md`](seed/SEED.md) §4. Summary: reconciliation-runs
(start/get/list/dashboard + complete/fail/partial + leakage-cases), leakage-cases
(open/get/list/dashboard + investigate/resolve/write-off/false-positive),
assurance-rules (create/get/list/active + update + activate/disable/archive).

## 6. Gotchas

1. **No `X-Tenant-Id` header** — tenant is bound to the JWT.
2. **Need identity-tenancy running** for any call — its JWKS verifies your token.
3. **Money is integer minor units** on leakage amounts.
4. **Lifecycle actions are state-sensitive** — e.g. you can only `complete` a
   `RUNNING` run; otherwise 409/422.
5. **This is a detection/reporting plane** — it never mutates other domains'
   data; it reads and records its own findings.

## 7. Smoke-test

```bash
cd services/revenue-assurance
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```
