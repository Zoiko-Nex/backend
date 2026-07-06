# finance-fabric-ledger — Frontend API Integration Guide

The double-entry general ledger: journal entries + balanced ledger lines, the
financial system of record (ZN-ADR Class A). For seeded data and bodies see
[`seed/SEED.md`](seed/SEED.md).

Invariants:
- **Auth via identity-tenancy.** Bearer JWT; tenant/brand from the token, never a
  header. `/health` is public.
- **Double-entry.** Every journal entry must balance — `total debits == total
  credits` — and have ≥2 lines. The DB enforces it; the API rejects unbalanced
  entries with 422.
- **Exact money (ZN-ADR-011).** `amount_minor_units` integer minor units + ISO
  4217 currency, never floats.
- **Class A append-only.** Entries are never edited or deleted — corrections post
  a `REVERSAL` entry via `POST /{id}/reversal`.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8084` |
| Token issuer | identity-tenancy `http://localhost:8080` |

## 2. Configuration

Environment variables read by `internal/config/config.go` (see
[`.env.example`](.env.example) for placeholders and rationale).

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `GRPC_ADDR` | No | `:50055` | Internal gRPC listen address |
| `HTTP_ADDR` | No | `:8084` | HTTP REST gateway listen address |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list |
| `POSTGRES_DSN` | **Yes** | none — fails closed at boot | Postgres DSN for the `finance` Class A schema; must use `sslmode=require`/`verify-full` unless `ALLOW_INSECURE_DB=true` |
| `ALLOW_INSECURE_DB` | No | `false` | Permits `sslmode=disable` in `POSTGRES_DSN`; local dev only |
| `IDENTITY_JWKS_URL` | No | `""` (dev fallback) | JWKS endpoint of identity-tenancy used to verify RS256 JWTs |
| `KAFKA_BROKERS` | No | `""` | Comma-separated Kafka brokers for the transactional outbox relay |
| `OUTBOX_POLL_INTERVAL` | No | `5s` | Outbox relay poll interval (Go duration string) |
| `OUTBOX_BATCH_SIZE` | No | `100` | Max outbox rows relayed per poll cycle |

## 3. Auth — federated

Verifies RS256 JWTs against identity-tenancy's JWKS (`IDENTITY_JWKS_URL` on the
backend). Mint a dev token:

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → Bearer against :8084
```
Tenant is bound to the token. **No `X-Tenant-ID` header.**

## 4. Posting a journal entry

```js
await fetch(`${BASE}/v1/journal-entries`, {
  method: "POST",
  headers: { "Content-Type": "application/json", Authorization: `Bearer ${token}` },
  body: JSON.stringify({
    entry_type: "INVOICE",
    source_aggregate_type: "Invoice",
    source_aggregate_id: "<uuid>",
    currency_code: "USD",
    ledger_period: "2026-06",
    lines: [
      { account_code: "1100", account_name: "Accounts Receivable", debit_credit: "D", amount_minor_units: 6500, currency_code: "USD" },
      { account_code: "4000", account_name: "Service Revenue",     debit_credit: "C", amount_minor_units: 6500, currency_code: "USD" },
    ],
  }),
});
```
Sum of `D` lines must equal sum of `C` lines, else **422**.

## 5. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```

| HTTP | Meaning |
|---|---|
| 400 | Bad/missing field, malformed JSON, `<2` lines, missing `account_code` query |
| 401 | Token missing/expired/invalid |
| 404 | Entry doesn't exist |
| 422 | Unbalanced entry / already-reversed |
| 500 | Transient (`retryable:true`) |

## 6. Endpoint matrix

See [`seed/SEED.md`](seed/SEED.md) §4. Summary: `POST/GET/GET{id}` journal
entries, `POST /{id}/reversal`, `GET /v1/ledger-lines?account_code=`.

## 7. Gotchas

1. **No `X-Tenant-ID` header** — tenant is bound to the JWT.
2. **Entries must balance and have ≥2 lines** — otherwise 422/400.
3. **Money is integer minor units** — never a decimal.
4. **Entries can't be edited** — reverse them (`POST /{id}/reversal`); a second
   reversal of the same entry returns 409/422.
5. **`GET /v1/ledger-lines` requires `?account_code=`.**

## 8. Smoke-test

```bash
cd services/finance-fabric-ledger
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```
