# billing-invoice — Seed Data & Frontend Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Seeds one fully-formed tenant (Acme Telecom) with bill cycles, an **ISSUED**
invoice (line items + a credit note) and a **DRAFT** invoice, so
the frontend and tests integrate against **real, deterministic data**.

All IDs below are **fixed** and safe to hard-code in dev/test config.

> **Auth model.** billing-invoice does **not** issue tokens. It verifies RS256
> JWTs minted by **identity-tenancy** against that service's JWKS. The seed
> tenant/brand match an identity-tenancy admin token, and account/customer IDs
> match the **customer-account** seed.

---

## 1. How to apply the seed

```bash
cd services/billing-invoice

migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=billing_schema_migrations" up

go run ./seed          # no psql needed; uses the pgx driver
# — or —
psql "$POSTGRES_DSN" -f seed/seed.sql
```

Then start both services and run the smoke test:

```bash
cd services/identity-tenancy && go run ./cmd/server &              # HTTP :8080
cd services/billing-invoice
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &   # HTTP :8092, gRPC :50058
bash ./scripts/smoke_test.sh
```

---

## 2. Base URLs, headers & auth

| | |
|---|---|
| **REST base URL (dev)** | `http://localhost:8092` |
| **Identity service (token issuer)** | `http://localhost:8080` |
| **Auth header** | `Authorization: Bearer <access_token>` |
| **Correlation (optional)** | `X-Correlation-ID: <uuid>` — echoed back |

**Tenant is NOT a header.** It is read from the JWT claims (`ten_…`/`brnd_…`
prefixes are stripped to bare UUIDs). Mint an admin token:

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
```

---

## 3. Seeded data (tenant **Acme Telecom**, `1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d`)

### Bill cycles
| Cycle | ID | Status | Use for |
|---|---|---|---|
| Last month | `bc000001-…0001` | `INVOICED` | Reads. |
| Current | `bc000002-…0002` | `OPEN` | `POST /v1/bill-cycles/{id}/close`. |

### Invoices (account `ac000001-…0001`, customer `cc000001-…0001`)
| Invoice | ID | Number | Status | Total | Use for |
|---|---|---|---|---|---|
| Issued | `1b000001-…0001` | `INV-2026-0001` | `ISSUED` | `55000` minor = **$550.00** | Reads; credit/debit notes; immutability (line-item add → `422`). |
| Draft | `1b000002-…0002` | `INV-2026-0002` | `DRAFT` | `0` | `add line-item` → `submit` → `issue` (by a different user) / `cancel`. |

`1b000001` line items: `1e000001` (plan, $440.00) + `1e000002` (roaming, $110.00).

### Credit note
| Note | ID | Invoice | Amount |
|---|---|---|---|
| Billing error | `cd000001-…0001` | `1b000001` | `5500` minor = **$55.00** |

> Money is integer **minor units** (ZN-ADR-011). Divide by 100 at display time.

---

## 4. Endpoint reference

Live Swagger UI: **http://localhost:8092/swagger**. All `/v1` routes require a Bearer token.

### Invoices
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/invoices` | `{account_id, customer_id, currency_code, bill_cycle_id?}` | `201` |
| `GET /v1/invoices` | `?account_id&limit&offset` | `200 {items}` |
| `GET /v1/invoices/{id}` | — | `200 {invoice, line_items}` · `404` |
| `POST /v1/invoices/{id}/line-items` | `{line_description, unit_amount_minor_units, tax_amount_minor_units?}` | `201` · `422` if not DRAFT |
| `POST /v1/invoices/{id}/submit` | — | `200` PENDING_APPROVAL |
| `POST /v1/invoices/{id}/issue` | `{evidence_id?}` | `200` ISSUED (must be a different user from the submitter) |
| `POST /v1/invoices/{id}/cancel` | `{reason?, evidence_id?}` | `200` CANCELLED |

### Credit / debit notes (invoice must be ISSUED)
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/invoices/{id}/credit-notes` | `{reason_code, amount_minor_units, tax_minor_units?}` | `201` · `422` if invoice not ISSUED |
| `GET /v1/invoices/{id}/credit-notes` | — | `200 {items}` |
| `POST /v1/invoices/{id}/debit-notes` | `{reason_code, amount_minor_units, tax_minor_units?}` | `201` · `422` |
| `GET /v1/invoices/{id}/debit-notes` | — | `200 {items}` |

### Bill cycles
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/bill-cycles` | `{account_id, customer_id, cycle_type?, cycle_start_at?, cycle_end_at?}` | `201` |
| `GET /v1/bill-cycles` | `?account_id&limit&offset` | `200 {items}` |
| `GET /v1/bill-cycles/{id}` | — | `200` · `404` |
| `POST /v1/bill-cycles/{id}/close` | — | `200` CLOSED · `422` |

---

## 5. Copy-paste examples

```bash
BASE=http://localhost:8092
IDENTITY=http://localhost:8080
TOKEN=$(curl -s -X POST $IDENTITY/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}' \
  | sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p')

# Read the issued invoice + line items
curl -s $BASE/v1/invoices/1b000001-0000-4000-8000-000000000001 -H "Authorization: Bearer $TOKEN"

# Raise a credit note against it
curl -s -X POST $BASE/v1/invoices/1b000001-0000-4000-8000-000000000001/credit-notes \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"reason_code":"GOODWILL","amount_minor_units":1000,"tax_minor_units":100}'

# Drive the draft invoice: add a line, then issue
curl -s -X POST $BASE/v1/invoices/1b000002-0000-4000-8000-000000000002/line-items \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"line_description":"Setup fee","unit_amount_minor_units":2000,"tax_amount_minor_units":200}'
curl -s -X POST $BASE/v1/invoices/1b000002-0000-4000-8000-000000000002/issue \
  -H "Authorization: Bearer $TOKEN"
```

---

## 6. Error envelope

```json
{ "code": "BUSINESS_ERROR", "message": "invoice is ISSUED — monetary fields are immutable", "retryable": false }
```

Codes: `INVALID_INPUT` (`400`), `UNAUTHORIZED` (`401`), `NOT_FOUND` (`404`),
`BUSINESS_ERROR` (`422` — invalid transition / immutability / note on non-issued
invoice), `INTERNAL_ERROR` (`500`).

---

## 7. Domain ownership & flow

This service owns invoices and their corrections. It does **not** own tax
calculation (Tax & Jurisdiction), payment state (Payments), or the finance
ledger. Once an invoice is `ISSUED` it is **Class A** (immutable, ZN-ADR-012):
no monetary field may change — adjustments flow through credit notes
(over-billed) and debit notes (under-billed). Issuance emits
`billing.invoice.issued.v1` via the transactional outbox.

---

## 8. ⚠️ Production note

These IDs are **for development/testing only**. Do not seed into production.
