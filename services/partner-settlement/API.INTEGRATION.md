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

## 2. Configuration

Env vars read by `internal/config/config.go` (plus `IDENTITY_JWKS_URL`
consumers in `internal/delivery/http/jwt.go`). See `.env.example` for a full
copyable template.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `HTTP_ADDR` | No | `:8086` | REST gateway listen address |
| `GRPC_ADDR` | No | `:50063` | Internal gRPC listen address (proto registration pending) |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list |
| `POSTGRES_DSN` | **Yes** | *(none — fails closed at boot)* | Database connection string; must not be `sslmode=disable` unless `ALLOW_INSECURE_DB=true` |
| `ALLOW_INSECURE_DB` | No | `false` | Local-dev-only opt-in to permit `sslmode=disable` |
| `REDIS_ADDR` | No | `localhost:6379` | Redis cache address |
| `REDIS_PASSWORD` | No | *(empty)* | Redis auth password |
| `KAFKA_BROKERS` | No | `localhost:9092` | Comma-separated Kafka brokers for the transactional outbox relay |
| `IDENTITY_JWKS_URL` | No* | *(empty)* | identity-tenancy JWKS endpoint to verify RS256 JWTs; if empty, requires `ALLOW_DEV_JWT=true` or boot fails closed |
| `JWT_EXPECTED_ISSUER` | No | *(empty = skip check)* | Optional JWT `iss` claim validation |
| `JWT_EXPECTED_AUDIENCE` | No | *(empty = skip check)* | Optional JWT `aud` claim validation |
| `ALLOW_DEV_JWT` | No | `false` | Local-dev-only opt-in to self-mint/self-trust a JWT signing key when `IDENTITY_JWKS_URL` is unset |
| `EVIDENCE_LEDGER_URL` | No | `http://evidence-ledger:8080` | Evidence Ledger (Domain 13) base URL |
| `JURISDICTION_POLICY_URL` | No | `http://jurisdiction-policy:8090` | Jurisdiction & Tax Engine (Domain 10) base URL |
| `IDEMPOTENCY_STORE_TYPE` | No | `postgres` | Backing store for idempotency-key fingerprint/response cache |

\* `IDENTITY_JWKS_URL` has no default value but the service will still boot
without it if `ALLOW_DEV_JWT=true`; otherwise startup fails closed.

## 3. Auth — federated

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

## 4. Error envelope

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

## 5. Money & corrections

```js
const dollars = costLine.cost_amount_minor_units / 100;   // 1250000 → 12500.00
```
To correct a cost line, call `POST /v1/partner-cost-lines/{id}/reverse` — it writes
a **reversal row** referencing the original. Never expect an in-place edit.

## 6. State machines (why you get 409/422)

- **Settlement run:** `DRAFT → CALCULATED → UNDER_REVIEW → APPROVED → SETTLED`,
  with a `DISPUTED` branch. Actions: `calculate`, `submit-for-review`, `approve`,
  `settle`, `dispute`.
- **Dispute:** `OPEN → UNDER_INVESTIGATION → RESOLVED / REJECTED / ESCALATED`.
  Actions: `investigate`, `resolve`, `reject`, `escalate`.

## 7. Endpoint matrix

See [`seed/SEED.md`](seed/SEED.md) §4 for the full list and bodies. Summary:
cost-lines (record/get/list/reverse + sum-by-partner/type), settlement-runs
(create/get/list/dashboard + 5 lifecycle actions + disputes), settlement-disputes
(open/get/list/dashboard + 4 lifecycle actions).

## 8. Gotchas

1. **No `X-Tenant-Id` header** — tenant is bound to the JWT.
2. **`sum-by-partner` requires `?partner_id=`** — omitting it returns 400.
3. **Money is integer minor units** — never a decimal.
4. **Cost lines can't be edited** — reverse them; a reversed line returns 409 on
   a second reverse.
5. **Lifecycle actions are order-sensitive** — a SETTLED run rejects further
   transitions (409/422).

## 9. Smoke-test

```bash
cd services/partner-settlement
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```
