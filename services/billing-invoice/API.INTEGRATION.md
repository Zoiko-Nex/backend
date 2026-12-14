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

## 2. Configuration

Backend environment variables (see `.env.example`). Not consumed by the
frontend directly, but relevant when standing up a local/dev instance to
integrate against.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `POSTGRES_DSN` | Yes (no default) | — | Postgres DSN for the billing-invoice schema. Missing value fails closed at boot. |
| `ALLOW_INSECURE_DB` | No | `false` | Permits `sslmode=disable`. Local dev only. |
| `GRPC_ADDR` | No | `:50058` | Internal gRPC listen address (mTLS; not for browser use). |
| `HTTP_ADDR` | No | `:8092` | Public REST listen address. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `IDENTITY_JWKS_URL` | No | *(empty)* | JWKS endpoint of identity-tenancy for verifying RS256 JWTs. If empty, requires `ALLOW_DEV_JWT=true`. |
| `JWT_EXPECTED_ISSUER` | No | *(empty)* | Expected `iss` claim on verified JWTs; skipped if empty. |
| `JWT_EXPECTED_AUDIENCE` | No | *(empty)* | Expected `aud` claim on verified JWTs; skipped if empty. |
| `ALLOW_DEV_JWT` | No | `false` | Opt-in to a self-minted, self-trusted dev JWT key when `IDENTITY_JWKS_URL` is empty. Never `true` outside local dev. |
| `TAX_JURISDICTION_GRPC_ADDR` | No | `localhost:50065` | gRPC address of the Tax & Jurisdiction service. |
| `TAX_JURISDICTION_URL` | No | `http://localhost:8089` | REST URL of the Tax & Jurisdiction service. |
| `CUSTOMER_ACCOUNT_URL` | No | `http://customer-account:8081` | REST URL of customer-account. Billing reads the invoiced account's jurisdiction and region from it, with the caller's token. |
| `KAFKA_BROKERS` | No | *(empty)* | Comma-separated Kafka brokers for the transactional outbox relay. |

---

## 3. Auth — federated, no login endpoint here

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

## 4. State machines

```
Invoice:    DRAFT ──submit──▶ PENDING_APPROVAL ──issue──▶ ISSUED
                 ↘ cancel                  ↘ cancel              ↘ cancel
                                                                  CANCELLED
            (maker-checker: the user who submits cannot issue; ISSUED is
             monetarily immutable)

Bill cycle: OPEN ──close──▶ CLOSED ──(invoiced)──▶ INVOICED
                 ◀──reopen──┘
```

---

## 5. Endpoints

All `/v1` routes require `Authorization: Bearer <token>`. Money fields are
integer minor units.

### Invoices
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/invoices` | `{account_id, customer_id, currency_code, bill_cycle_id?, invoice_number?}` | `201` Invoice (DRAFT) · `404 ACCOUNT_NOT_FOUND` · `422 ACCOUNT_CUSTOMER_MISMATCH` / `ACCOUNT_JURISDICTION_MISSING` · `403 ACCOUNT_LOOKUP_FORBIDDEN` (the account is read with the caller's own token, so the caller also needs customer read access) · `503 ACCOUNT_LOOKUP_UNAVAILABLE` |
| `GET /v1/invoices` | `?account_id&limit&offset` | `200 {items}` |
| `GET /v1/invoices/{id}` | — | `200 {invoice, line_items}` · `404` |
| `POST /v1/invoices/{id}/line-items` | `{line_description, unit_amount_minor_units, tax_amount_minor_units?, quantity?}` | `201` · `422` if not DRAFT |
| `POST /v1/invoices/{id}/submit` | — | `200` PENDING_APPROVAL · `401` no identity · `422` not DRAFT |
| `POST /v1/invoices/{id}/issue` | `{evidence_id?}` | `200` ISSUED · `403 SELF_APPROVAL` if you submitted it · `422` not PENDING_APPROVAL |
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

## 6. Error envelope

```json
{ "code": "BUSINESS_ERROR", "message": "invoice is ISSUED — monetary fields are immutable", "retryable": false }
```

| HTTP | `code` | Meaning |
|---|---|---|
| `400` | `INVALID_INPUT` | Malformed body or missing required field. |
| `401` | `UNAUTHORIZED` / `MISSING_TENANT` / `IDENTITY_REQUIRED` | Missing/invalid token, no tenant claim, or no caller identity to record on a submit/issue. |
| `403` | `SELF_APPROVAL` | The caller submitted this invoice, so a different user must issue it. |
| `403` | `UNAUTHORIZED` | Token lacks a billing scope / admin role. |
| `404` | `NOT_FOUND` | No such invoice / bill cycle for this tenant. |
| `422` | `BUSINESS_ERROR` | Illegal transition, immutability violation, or note on a non-issued invoice. |
| `500` | `INTERNAL_ERROR` | Unexpected fault (`retryable: true`). |

---

## 7. Quick verification

```bash
bash ./scripts/smoke_test.sh    # expect: ✔ All N endpoint checks passed.
```

See [`seed/SEED.md`](seed/SEED.md) for fixed IDs and copy-paste curl examples.

## Invoice jurisdiction

A new invoice takes its `jurisdiction_code` and `data_residency_region` from the account in customer-account, which owns them. Line items use the invoice's region. Billing reads the account with the caller's own token, so the caller also needs read access to customer-account. If the account is unknown, belongs to another customer, or has no jurisdiction, the invoice is refused; billing never assumes a jurisdiction.
