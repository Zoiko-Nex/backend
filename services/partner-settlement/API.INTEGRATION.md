# partner-settlement — Frontend API Integration Guide

Owns partner economics: cost lines (wholesale, revenue share, commission, carrier,
ILD), settlement runs, and disputes (ZN-ADR Domain 11). For seeded data and bodies
see [`seed/SEED.md`](seed/SEED.md).

Invariants:
- **Auth via identity-tenancy.** Bearer JWT; tenant/brand from the token, never a
  header. `/health` is public.
- **Exact money (ZN-ADR-011).** All `*_minor_units` are integer minor units +
  ISO 4217 currency, never floats.
- **Class A cost lines are append-only.** Corrections are reversal rows
  (`POST /{id}/reverse`), never edits — the chain stays auditable.
- **State machines.** Runs and disputes have strict lifecycles; illegal
  transitions return 409/422.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8086` |
| Token issuer | identity-tenancy `http://localhost:8080` |
| gRPC `:50063` | Internal only (proto registration pending). |

## 2. Auth — federated

Verifies RS256 JWTs against identity-tenancy's JWKS (`IDENTITY_JWKS_URL` on the
backend). Mint a dev token:

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → Bearer against :8086
```
Tenant is bound to the token. **No `X-Tenant-Id` header.**

## 3. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```

| HTTP | Meaning |
|---|---|
| 400 `INVALID_INPUT` | Bad/missing field, malformed JSON, missing required query param |
| 401 `UNAUTHORIZED` | Token missing/expired/invalid |
| 404 | Resource doesn't exist |
| 409 / 422 | Illegal lifecycle transition / already-performed action |
| 500 `INTERNAL_ERROR` | Transient (`retryable:true`) |

## 4. Money & corrections

```js
const dollars = costLine.cost_amount_minor_units / 100;   // 1250000 → 12500.00
```
To correct a cost line, call `POST /v1/partner-cost-lines/{id}/reverse` — it writes
a **reversal row** referencing the original. Never expect an in-place edit.

## 5. State machines (why you get 409/422)

- **Settlement run:** `DRAFT → CALCULATED → UNDER_REVIEW → APPROVED → SETTLED`,
  with a `DISPUTED` branch. Actions: `calculate`, `submit-for-review`, `approve`,
  `settle`, `dispute`.
- **Dispute:** `OPEN → UNDER_INVESTIGATION → RESOLVED / REJECTED / ESCALATED`.
  Actions: `investigate`, `resolve`, `reject`, `escalate`.

## 6. Endpoint matrix

See [`seed/SEED.md`](seed/SEED.md) §4 for the full list and bodies. Summary:
cost-lines (record/get/list/reverse + sum-by-partner/type), settlement-runs
(create/get/list/dashboard + 5 lifecycle actions + disputes), settlement-disputes
(open/get/list/dashboard + 4 lifecycle actions).

## 7. Gotchas

1. **No `X-Tenant-Id` header** — tenant is bound to the JWT.
2. **`sum-by-partner` requires `?partner_id=`** — omitting it returns 400.
3. **Money is integer minor units** — never a decimal.
4. **Cost lines can't be edited** — reverse them; a reversed line returns 409 on
   a second reverse.
5. **Lifecycle actions are order-sensitive** — a SETTLED run rejects further
   transitions (409/422).

## 8. Smoke-test

```bash
cd services/partner-settlement
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```
