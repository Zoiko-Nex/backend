# billing-invoice — Frontend API Integration Guide

Everything the frontend needs to integrate with the Billing & Invoice service.
For seeded test data and per-endpoint bodies, see [`seed/SEED.md`](seed/SEED.md).
Live API docs: **http://localhost:8092/swagger**.

This service owns **bill cycles, invoices, line items, credit notes, debit notes**
and the invoice-immutability invariant (domain 9). Invariants the frontend must
respect:

- **Class A immutability (ZN-ADR-012).** Once an invoice is `ISSUED`, no monetary
  field changes. Corrections are credit notes (over-billed) / debit notes
  (under-billed) — never edits. Adding a line item to an issued invoice → `422`.
- **Exact money (ZN-ADR-011).** All amounts are integer **minor units** + currency.
  `55000` + `USD` = `$550.00`. Never floats.
- **Tenant from the token.** `tenant_id`/`brand_id` come from the JWT, never a
  header or body.
- **Ownership boundary.** This service does not compute tax, capture payment, or
  own the ledger — those are Tax & Jurisdiction, Payments, and Finance Fabric.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8092` |
| Token issuer (identity-tenancy) | `http://localhost:8080` |
| Protocol | JSON over HTTP/1.1 |
| gRPC `:50058` | **Internal only — do NOT call from the browser.** |

---

## 2. Auth — federated, no login endpoint here

billing-invoice **verifies** RS256 JWTs issued by identity-tenancy against its
JWKS (`IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`, set on the backend).

| Header | When | Format |
|---|---|---|
| `Authorization: Bearer <token>` | Every route except `/health`, `/swagger*` | JWT from identity-tenancy |
| `X-Correlation-ID: <uuid>` | Optional | Echoed back; auto-generated if omitted |

Missing/invalid token → `401`; token without a billing scope (or admin role) →
`403`. Mint a dev/admin token:

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
```

---

## 3. State machines

```
Invoice:    DRAFT ──submit/issue──▶ PENDING_APPROVAL ──issue──▶ ISSUED
                 ↘ cancel                       ↘ cancel              ↘ cancel
                                                                       CANCELLED
            (issue auto-submits a DRAFT; ISSUED is monetarily immutable)

Bill cycle: OPEN ──close──▶ CLOSED ──(invoiced)──▶ INVOICED
                 ◀──reopen──┘
```

---

## 4. Endpoints

All `/v1` routes require `Authorization: Bearer <token>`. Money fields are
integer minor units.

### Invoices
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/invoices` | `{account_id, customer_id, currency_code, bill_cycle_id?, invoice_number?}` | `201` Invoice (DRAFT) |
| `GET /v1/invoices` | `?account_id&limit&offset` | `200 {items}` |
| `GET /v1/invoices/{id}` | — | `200 {invoice, line_items}` · `404` |
| `POST /v1/invoices/{id}/line-items` | `{line_description, unit_amount_minor_units, tax_amount_minor_units?, quantity?}` | `201` · `422` if not DRAFT |
| `POST /v1/invoices/{id}/issue` | `{evidence_id?}` | `200` ISSUED |
| `POST /v1/invoices/{id}/cancel` | `{reason?, evidence_id?}` | `200` CANCELLED · `422` |

### Credit / debit notes (invoice must be ISSUED)
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/invoices/{id}/credit-notes` | `{reason_code, amount_minor_units, tax_minor_units?, reason_description?}` | `201` · `422` if not ISSUED |
| `GET /v1/invoices/{id}/credit-notes` | — | `200 {items}` |
| `POST /v1/invoices/{id}/debit-notes` | `{reason_code, amount_minor_units, tax_minor_units?}` | `201` · `422` |
| `GET /v1/invoices/{id}/debit-notes` | — | `200 {items}` |

### Bill cycles
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/bill-cycles` | `{account_id, customer_id, cycle_type?, cycle_start_at?, cycle_end_at?, jurisdiction_code?}` | `201` |
| `GET /v1/bill-cycles` | `?account_id&limit&offset` | `200 {items}` |
| `GET /v1/bill-cycles/{id}` | — | `200` · `404` |
| `POST /v1/bill-cycles/{id}/close` | — | `200` CLOSED · `422` |

> JSON keys on returned objects are PascalCase (`InvoiceID`, `TotalMinorUnits`,
> `Status`, …) — they mirror the Go aggregate. Read with that exact casing.

---

## 5. Error envelope

```json
{ "code": "BUSINESS_ERROR", "message": "invoice is ISSUED — monetary fields are immutable", "retryable": false }
```

| HTTP | `code` | Meaning |
|---|---|---|
| `400` | `INVALID_INPUT` | Malformed body or missing required field. |
| `401` | `UNAUTHORIZED` / `MISSING_TENANT` | Missing/invalid token, or no tenant claim. |
| `403` | `UNAUTHORIZED` | Token lacks a billing scope / admin role. |
| `404` | `NOT_FOUND` | No such invoice / bill cycle for this tenant. |
| `422` | `BUSINESS_ERROR` | Illegal transition, immutability violation, or note on a non-issued invoice. |
| `500` | `INTERNAL_ERROR` | Unexpected fault (`retryable: true`). |

---

## 6. Quick verification

```bash
bash ./scripts/smoke_test.sh    # expect: ✔ All N endpoint checks passed.
```

See [`seed/SEED.md`](seed/SEED.md) for fixed IDs and copy-paste curl examples.
