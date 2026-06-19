# rating-charging — Frontend & Service Integration Guide

Everything integration teams need to call the Rating & Charging service (Domain 7).
For seeded test data see [`seed/SEED.md`](seed/SEED.md).

The Rating & Charging service owns two separate billing paths (ZN-ADR-008):
- **Prepaid (OCS)** — real-time balance reserve → debit cycle
- **Postpaid** — offline rating → accumulation to bill cycle

Invariants callers must respect:

- **Exact money (ZN-ADR-011).** All amounts are integer **minor units** + currency code.
  `5000` + `USD` = `$50.00`. Never floats.
- **Idempotency required.** `POST /v1/prepaid/reserve` requires an `idempotency_key`.
  Duplicate requests with the same key return the existing reservation.
- **OCS state machine.** A reservation must reach `RESERVED` before it can be debited.
  Debiting a `REJECTED` or `TIMED_OUT` reservation returns `422`.
- **Evidence before outbox.** Producing services must call evidence-ledger and store
  the returned `evidence_id` on the rated charge before writing the outbox event.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8085` |
| Protocol | JSON over HTTP/1.1 |
| gRPC addr | `:50057` (internal service-to-service only) |

---

## 2. Headers & Auth — X-Tenant-ID required per request

All routes except `GET /health` require the `X-Tenant-ID` header.

| Header | When | Format |
|---|---|---|
| `X-Tenant-ID: <uuid>` | Every route except `/health` | UUID v4 of the tenant |
| `X-Correlation-ID: <uuid>` | Optional — echoed back | UUID v4 |

Missing `X-Tenant-ID` → `400 INVALID_INPUT`.

```bash
curl -s http://localhost:8085/health

curl -s -X POST http://localhost:8085/v1/balance-accounts \
  -H 'Content-Type: application/json' \
  -H 'X-Tenant-ID: 10000000-0000-0000-0000-000000000001' \
  -d '{"brand_id":"20000000-0000-0000-0000-000000000001","subscriber_id":"...","account_id":"...","customer_id":"...","currency_code":"USD","initial_balance":10000}'
```

---

## 3. OCS State Machine (Prepaid)

```
Reserve → REQUESTED → RESERVED → AUTHORISED → DEBITED
                   ↘ REJECTED             ↘ REFUND_ISSUED
                   ↘ TIMED_OUT
```

Once a reservation reaches `DEBITED` or `REFUND_ISSUED` it is immutable (Class A).

---

## 4. Endpoints

### Health
| Method & Path | Auth | Body | Success |
|---|---|---|---|
| `GET /health` | None | — | `200 {"status":"healthy","service":"rating-charging"}` |

### Balance accounts (Prepaid)
| Method & Path | Auth | Body | Success |
|---|---|---|---|
| `POST /v1/balance-accounts` | X-Tenant-ID | `{brand_id, subscriber_id, account_id, customer_id, currency_code, initial_balance}` | `201` BalanceAccount |

### Prepaid OCS
| Method & Path | Auth | Body | Success |
|---|---|---|---|
| `POST /v1/prepaid/reserve` | X-Tenant-ID | `{subscriber_id, idempotency_key, currency_code, amount_minor_units, ...}` | `201` Reservation (RESERVED) · `422` insufficient balance |
| `POST /v1/prepaid/debit` | X-Tenant-ID | `{reservation_id, actual_amount_minor_units}` | `200` Reservation (DEBITED) · `422` invalid state |

### Postpaid rating
| Method & Path | Auth | Body | Success |
|---|---|---|---|
| `POST /v1/postpaid/rate` | X-Tenant-ID | `{normalised_usage_id, subscriber_id, account_id, customer_id, product_id, catalog_version_id, amount_minor_units, currency_code, usage_type, quantity, quantity_unit, usage_occurred_at}` | `201` RatedCharge |

---

## 5. Error handling

```json
{"code": "INVALID_INPUT", "message": "Missing mandatory X-Tenant-ID header."}
```

| HTTP | `code` | Meaning |
|---|---|---|
| `400` | `INVALID_INPUT` | Missing required field or header. |
| `422` | `BUSINESS_ERROR` | Insufficient balance, invalid OCS state transition. |
| `500` | `INTERNAL_ERROR` | Unexpected fault. |

---

## 6. Quick verification

```bash
POSTGRES_DSN="postgresql://postgres:zoikonex_dev_secret@localhost:5432/zoikonex?sslmode=disable" \
  go run ./cmd/server

bash ./scripts/smoke_test.sh
```

See [`seed/SEED.md`](seed/SEED.md) for seeded IDs and curl examples.
