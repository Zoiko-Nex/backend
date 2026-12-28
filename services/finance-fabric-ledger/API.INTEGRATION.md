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

All routes except `/health` require `Bearer` auth (JWT verified against
identity-tenancy's JWKS), the `ledger` scope, and a tenant bound to the token
(`RequireTenantID` — **no `X-Tenant-ID` header**, per architecture rule).

| Method & Path | Auth | Body | Success |
|---|:---:|---|---|
| `GET /health` | – | – | 200 |
| `POST /v1/journal-entries` | Bearer + `ledger` scope | `{entry_type, source_aggregate_type, source_aggregate_id, currency_code, description?, data_residency_region?, jurisdiction_code?, policy_version_id?, ledger_period?, causation_id?, lines: [{account_code, account_name, debit_credit, amount_minor_units (int64), currency_code, tax_category?, description?}] }` (≥2 lines) | 201 journal entry (lines' `D` sum must equal `C` sum, else 422) |
| `GET /v1/journal-entries` | Bearer + `ledger` scope | query: `ledger_period?, limit? (default 20), offset? (default 0)` | 200 `{journal_entries:[…], count}` |
| `GET /v1/journal-entries/{id}` | Bearer + `ledger` scope | – | 200 journal entry / 404 |
| `POST /v1/journal-entries/{id}/reversal` | Bearer + `ledger` scope | `{causation_id?}` (`created_by` is the token's `sub`) | 201 reversal journal entry (`entry_type: REVERSAL`) / 422 if already reversed |
| `GET /v1/accounting-periods` | Bearer + `finance:read` | query: `period?, limit?, offset?` | 200 `{data:[{period, closed, reason, changed_by, created_at}]}`, newest decision first |
| `POST /v1/accounting-periods/{period}/close`, `/reopen` | a person with `finance:period:manage` (tenant admins have it) | `{reason}` | 200 · 409 already so, no reason, or the month has not ended |
| `POST /v1/closed-period-checks` | platform service, scope `platform:finance:period-check`, `X-Tenant-ID` | `{period}` | 200 `{closed}` |
| `GET /v1/ledger-lines` | Bearer + `ledger` scope | query: `account_code` (**required**), `ledger_period?, limit? (default 50), offset? (default 0)` | 200 `{account_code, ledger_period, lines:[…]}` / 400 if `account_code` missing |

**Closed months.** A month (`2026-06`) is open until the tenant closes it. Nothing can then
be posted to it: 422 `PERIOD_CLOSED`. Reversing an entry of a closed month posts the
reversal to the current month and leaves the closed one as it was. An entry sent without
`ledger_period` belongs to the current month (UTC). Every decision is kept.

Journal entry / line response fields carry `amount_minor_units` as `int64` plus
`currency_code` (ISO 4217) per ZN-ADR-011 — never a decimal/float. For fully
worked request/response payloads and seed fixtures, see
[`seed/SEED.md`](seed/SEED.md) §4.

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

### Reconciliation read — INT-REC-001 third leg

| Method & Path | Auth | Query | Success |
|---|---|---|---|
| `GET /v1/reconciliation/journal-entries` | tenant JWT | `from`, `to` (RFC3339, required), `limit` | `200 {journal_entries, count, from, to, truncated}` |

Serves the integration domain the third leg of a three-way reconciliation. The
ledger is the authority on what it posted; it does **not** compute a
reconciliation, and this route must never grow into one.

It is separate from `GET /v1/journal-entries` because the shapes differ in a way
that matters. That route filters on `ledger_period` — a month — and pages
newest-first, so a reconciler asking about a six-hour window would fetch a month
and walk pages backwards. A reconciliation that has to paginate is one that will
silently miss the page it never asked for.

The window is **half-open**, `[from, to)`, so consecutive reconciliation periods
neither overlap nor leave a gap.

**`truncated: true` means the safety bound was hit and the window is incomplete.**
A caller must treat it as a failure, not as a short result — a reconciliation over
a truncated window reports completeness against data it did not have. The
integration-side client refuses it.

`correlation_id` is the cross-domain join key. Not `source_aggregate_id`: the
integration domain never sees a payment id, but both sides carry the correlation
id through the call that caused the entry.

