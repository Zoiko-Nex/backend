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

## 2. Configuration

Backend reads these environment variables (see `.env.example`). Never commit
real values — `POSTGRES_DSN` in particular carries a live credential in `.env`.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `POSTGRES_DSN` | Yes (no default) | — | Postgres connection string. Boot fails closed (`Validate()`) if unset or insecure, per CLAUDE.md §15. |
| `ALLOW_INSECURE_DB` | No | `false` | Set `true` only in local/dev to permit `sslmode=disable` on `POSTGRES_DSN`. Must stay `false` in staging/production. |
| `GRPC_ADDR` | No | `:50062` | Internal gRPC listen address. |
| `HTTP_ADDR` | No | `:8087` | HTTP REST gateway listen address. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `IDENTITY_JWKS_URL` | No (but required for real auth) | empty | JWKS endpoint of identity-tenancy used to verify RS256 JWTs. Empty forces the dev fallback path (see `ALLOW_DEV_JWT`). |
| `JWT_EXPECTED_ISSUER` | No | empty | Optional `iss` claim check. Empty = skip. |
| `JWT_EXPECTED_AUDIENCE` | No | empty | Optional `aud` claim check. Empty = skip. |
| `ALLOW_DEV_JWT` | No | `false` | Must be `true` to allow the self-minted/self-trusted dev JWT fallback when `IDENTITY_JWKS_URL` is empty. Never set in staging/production — this is an auth-bypass path. |
| `REDIS_ADDR` | No | `localhost:6379` | Redis address for verifier/JWKS-adjacent caching. |
| `REDIS_PASSWORD` | No | empty | Redis auth password. |
| `KAFKA_BROKERS` | No | empty (Kafka disabled) | Comma-separated Kafka broker list for the transactional outbox poller (CLAUDE.md P0-4). |

## 3. Auth — federated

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

## 4. Error envelope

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

## 5. Lifecycles (why you get 409/422)

- **Reconciliation run:** `RUNNING → COMPLETED / FAILED / PARTIAL`.
- **Leakage case:** `OPEN → UNDER_INVESTIGATION → RESOLVED / WRITTEN_OFF /
  FALSE_POSITIVE`.
- **Assurance rule:** `DRAFT → ACTIVE → DISABLED → ARCHIVED`.

## 6. Endpoint matrix

See [`seed/SEED.md`](seed/SEED.md) §4. Summary: reconciliation-runs
(start/get/list/dashboard + complete/fail/partial + leakage-cases), leakage-cases
(open/get/list/dashboard + investigate/resolve/write-off/false-positive),
assurance-rules (create/get/list/active + update + activate/disable/archive).

## 7. Gotchas

1. **No `X-Tenant-Id` header** — tenant is bound to the JWT.
2. **Need identity-tenancy running** for any call — its JWKS verifies your token.
3. **Money is integer minor units** on leakage amounts.
4. **Lifecycle actions are state-sensitive** — e.g. you can only `complete` a
   `RUNNING` run; otherwise 409/422.
5. **This is a detection/reporting plane** — it never mutates other domains'
   data; it reads and records its own findings.

## 8. Smoke-test

```bash
cd services/revenue-assurance
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```
