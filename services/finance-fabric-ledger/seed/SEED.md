# finance-fabric-ledger — Seed Data & Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Seeds Class A double-entry journal entries (debits = credits) with balanced
ledger lines for the Acme tenant, aligned with the identity-tenancy seed.

> **Auth model.** Verifies RS256 JWTs from identity-tenancy via its JWKS;
> tenant/brand from the verified claims (never a header). Start with
> `IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`.

---

## 1. How to apply

```bash
cd services/finance-fabric-ledger
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=finance_schema_migrations" up
go run ./seed
```

Run end-to-end:
```bash
( cd ../identity-tenancy && go run ./cmd/server & )                       # :8080
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &  # :8084
bash ./scripts/smoke_test.sh
```

---

## 2. Connection & auth

| | |
|---|---|
| REST base URL (dev) | `http://localhost:8084` |
| Token issuer | identity-tenancy `http://localhost:8080` |
| Auth | `Authorization: Bearer <token>` (every route except `/health`) |
| Tenant | bound to the JWT — no `X-Tenant-ID` header |

Resolves tenant `1a2b3c4d-…`, brand `9f8e7d6c-…`.

---

## 3. Seeded data — double-entry ledger (Class A, append-only)

| Journal entry | ID | Type | Total | Lines |
|---|---|---|---|---|
| May invoice | `ce000001-0000-4000-8000-000000000001` | `INVOICE` | $65.00 | D 1100 AR / C 4000 Service Revenue |
| Payment | `ce000002-0000-4000-8000-000000000002` | `PAYMENT` | $65.00 | D 1000 Cash / C 1100 AR |

Every entry obeys the **double-entry invariant**: `total_debit_minor_units =
total_credit_minor_units` (DB CHECK constraint). Amounts are integer minor units
(ZN-ADR-011). Class A: entries are append-only — corrections post a **REVERSAL**
entry via `POST /{id}/reversal`, never an edit.

`entry_type`: `INVOICE`, `PAYMENT`, `CREDIT_NOTE`, `DEBIT_NOTE`, `REFUND`,
`ADJUSTMENT`, `SETTLEMENT`, `WRITE_OFF`, `REVERSAL`.

---

## 4. Endpoint reference

All require `Authorization: Bearer <token>`.

| Method & Path | Body | Success |
|---|---|---|
| `GET /health` | – | 200 (public) |
| `POST /v1/journal-entries` | `{entry_type, source_aggregate_type, source_aggregate_id, currency_code, ledger_period?, description?, lines:[{account_code, account_name, debit_credit:"D"|"C", amount_minor_units, currency_code, tax_category?}]}` (≥2 lines, balanced) | 201 |
| `GET /v1/journal-entries` | query `ledger_period?, limit?, offset?` | 200 |
| `GET /v1/journal-entries/{id}` | – | 200 / 404 |
| `POST /v1/journal-entries/{id}/reversal` | `{reason}` | 201 reversal entry · 409/422 if already reversed |
| `GET /v1/ledger-lines` | **requires** `?account_code=` (+ `ledger_period?`) | 200 |

Posting an **unbalanced** entry (debits ≠ credits) or one with `<2` lines is
rejected (422 / 400).

---

## 5. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```
`UNAUTHORIZED` (401), `INVALID_INPUT` (400), not-found (404), unbalanced/illegal
(422), `INTERNAL_ERROR` (500, retryable).

---

## 6. ⚠️ Production note

Dev/test data only. Real journal entries are posted by upstream financial events
(billing, payments, settlement) through the API, always balanced and evidenced.
