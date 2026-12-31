# rating-charging — Frontend & API Integration Guide

The Rating & Charging engine for ZoikoNex (Domain 09). It handles real-time OCS reservations for prepaid balances and postpaid usage rating.

## 1. Connection Info

| | Value |
|---|---|
| REST Base URL (dev) | `http://localhost:8085` |
| gRPC (dev) | `localhost:50065` |
| Health Check | `GET /health` |
| Swagger UI | `GET /swagger` |

## 1a. Configuration — environment variables

See [`.env.example`](.env.example) for the full annotated file. `POSTGRES_DSN`
is the only variable with no safe default — the service refuses to boot
without it (fails closed rather than falling back to an insecure localhost
DSN).

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `GRPC_ADDR` | No | `:50057` | Internal gRPC listen address |
| `HTTP_ADDR` | No | `:8085` | REST listen address |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list |
| `POSTGRES_DSN` | **Yes** | — | This service's Postgres DSN (`rating` schema); empty fails `Validate()` at boot |
| `ALLOW_INSECURE_DB` | No | `false` | **Dev only.** Permits `sslmode=disable` on `POSTGRES_DSN`. Never `true` outside local dev. |
| `IDENTITY_JWKS_URL` | Effectively yes | *(empty)* | JWKS endpoint on identity-tenancy for verifying inbound JWTs; empty fails closed unless `ALLOW_DEV_JWT=true` |
| `JWT_EXPECTED_ISSUER` | No | *(empty)* | Optional `iss` claim check; empty skips the check |
| `JWT_EXPECTED_AUDIENCE` | No | *(empty)* | Optional `aud` claim check; empty skips the check |
| `ALLOW_DEV_JWT` | No | `false` | **Dev only.** Allows a self-trusted RSA key when `IDENTITY_JWKS_URL` is empty. Never `true` outside local dev — auth bypass. |
| `KAFKA_BROKERS` | No | *(empty)* | Comma-separated broker list the outbox poller publishes to |
| `OUTBOX_POLL_INTERVAL` | No | `5s` | Outbox poller sweep interval; also paces the OCS reservation-expiry sweeper |
| `OUTBOX_BATCH_SIZE` | No | `100` | Max events relayed per poll cycle |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No | *(empty)* | OTLP HTTP trace collector endpoint; empty uses the stdout exporter |

## 2. Auth & Headers

Authenticated routes require a RS256 JWT Issued by identity-tenancy.
- **Header**: `Authorization: Bearer <JWT>`
- **Idempotency**: `idempotency_key` is a **required body field** on `POST /v1/prepaid/reserve` (the domain layer rejects the reservation with `ErrMissingIdempotencyKey` if it's empty) — see the Gotchas section below for what "idempotent" actually covers on this service.
- **Tenant Isolation**: `tenant_id` is extracted from the JWT. **No `X-Tenant-Id` header required.**

**Customers' records (closure item 12).** Reading balance accounts and prepaid reservations also needs the permission `customer:record:back-office`; tenant admins have it, and a service's own token passes. Everyone else gets 403 `IDENTITY_CHECK_NEEDED`: support staff check the customer's identity and use the customer page (customer-account). Every view by a person is logged as `customer.records.viewed`.

### Required Scopes:
- `scope_rating_admin`: Balance account management.
- `scope_rating_ocs`: Real-time reservation/debit cycle.
- `scope_rating_internal`: CDR rating for mediation service.

### Getting a token

Get a token from identity-tenancy (`POST /oauth/v1/token`) and send it as `Authorization: Bearer <token>`. This service does not mint tokens.
## 3. Error Handling

All errors follow the ZoikoNex standard envelope (ZN-ADR-004):
```json
{
  "code": "INSUFFICIENT_BALANCE",
  "message": "Subscriber balance account has insufficient funds for reservation",
  "details": { "available": 100, "requested": 500 },
  "correlation_id": "uuid",
  "retryable": false
}
```

## 4. Endpoint Matrix

| Method | Path | Scope | Notes |
|---|---|---|---|
| `GET` | `/health` | None | Liveness check |
| `POST` | `/v1/balance-accounts` | `rating_admin` | Create OCS account for subscriber |
| `POST` | `/v1/prepaid/reserve` | `rating_ocs` | Ccr-Initial equivalent. Idempotent on `idempotency_key`; locks (`ReservedMinorUnits`) funds, then auto-authorises in the same call (see §5 "Why"). |
| `POST` | `/v1/prepaid/debit` | `rating_ocs` | Ccr-Terminate equivalent. Captures funds up to the reserved amount; fails if the reservation has expired or was already debited. |
| `POST` | `/v1/postpaid/rate` | `rating_internal` | Rate a CDR from mediation; appends an immutable rated charge and accumulates it into the open bill-cycle total. |

## 5. Why Prepaid Reserves/Debits in Real Time but Postpaid Accumulates

This split is the platform's P0-2 charging rule, and the code enforces it as two
separate aggregates rather than one generic "charge" path.

**Prepaid (`OCSReservation`, `internal/domain/rating/rating.go`)** — a subscriber
has no bill cycle to fall back on, so funds must be provably held before usage is
allowed to proceed. `ReservePrepaid` runs in one DB transaction that: checks the
idempotency key, checks `AvailableMinorUnits()` (`balance - already-reserved`) is
enough, locks the amount into `ReservedMinorUnits` on the balance account, and
writes a `REQUESTED → RESERVED` reservation. In this deployment the same call also
immediately transitions `RESERVED → AUTHORISED` (see the "Auto-authorise" comment
in `usecase.go`) — there's no separate network authorisation callback wired yet, so
reserve and authorise happen together instead of across two Gy/Ro exchanges. Every
transition writes an outbox event and only becomes final once `DebitPrepaid`
records the actually-consumed amount and moves the reservation to its terminal
`DEBITED` state.

**Postpaid (`RatedCharge`, same file)** — there is no per-session hold because the
subscriber is billed at the end of a cycle. `RatePostpaidUsage` never touches a
balance; it appends a Class A, immutable `RatedCharge` row for the CDR and adds its
amount into the open `bill_cycle_accumulations` total for that account/cycle
(creating the accumulation row if this is the first charge of the cycle). Nothing
here can be "insufficient" the way a prepaid reserve can — mediation feeds usage
in, and it accumulates until the bill run closes the cycle.

## 6. Gotchas

- **Reservations expire in 10 minutes, hard-coded.** `ReservePrepaid` sets
  `ExpiresAt = now + 10m` (`usecase.go`, not configurable via env). If `DebitPrepaid`
  is called after that window, it fails with `OCS reservation has expired — debit
  cannot be applied` even if nothing has swept it yet — the expiry check happens
  inline in `OCSReservation.Debit`, independent of the background sweeper.
- **A background sweeper reclaims expired holds, but only for `RESERVED` reservations.**
  `ExpireStaleReservations` runs on the same cadence as `OUTBOX_POLL_INTERVAL` and
  releases the hold back to `BalanceMinorUnits`/`ReservedMinorUnits`, moving the
  reservation to `TIMED_OUT`. A reservation that reached `AUTHORISED` before expiring
  is deliberately **not** auto-released — it's treated as an anomaly that should
  surface via monitoring rather than be silently unwound. In practice, since reserve
  auto-authorises in the same call, every reservation is already `AUTHORISED` by the
  time it's returned to the caller, so an un-debited reservation will sit past its
  10-minute expiry without the sweeper reclaiming it until that's changed.
- **Insufficient balance is a normal rejection, not a 500.** `AvailableMinorUnits()`
  (`balance - reserved`) is checked before locking funds; if it's short, reserve
  fails outright with no partial reservation and no outbox event.
- **`idempotency_key` is a request body field on `/v1/prepaid/reserve`, not the
  `Idempotency-Key` header.** A duplicate reserve call with the same key returns
  the existing reservation unchanged (true idempotent replay, no new hold, no new
  event). `/v1/prepaid/debit` has **no idempotency key at all** — calling debit
  twice for the same `reservation_id` relies on the aggregate's state machine
  (`AUTHORISED → DEBITED` is a one-way transition), so the second call fails with
  `DEBIT_FAILED` / an invalid-transition error rather than returning the original
  success response.
- **Debit can never exceed what was reserved.** `DebitPrepaid` rejects any amount
  greater than `ReservedMinorUnits` for that reservation as a data-integrity fault
  rather than silently clamping it — a partial debit (less than reserved) is fine
  and releases the unused remainder back to the balance.
- **`evidence_id` is mandatory on debit and on postpaid rating**, not optional —
  both `OCSReservation.Debit` and `AppendRatedCharge` reject an empty
  `evidence_id` before any outbox write (ZN-ADR-012).

## 7. Smoke Test

`scripts/smoke_test.sh` exercises health and balance-account creation end to end.
Set `TOKEN` to a JWT from identity-tenancy first:

```bash
TOKEN=<jwt> ./scripts/smoke_test.sh http://localhost:8085
```


## 5. Integration Code Examples

### JavaScript (Prepaid Reservation)
```javascript
const reserve = await fetch("http://localhost:8085/v1/prepaid/reserve", {
  method: "POST",
  headers: {
    "Authorization": `Bearer ${token}`,
    "Content-Type": "application/json",
    "Idempotency-Key": "unique-session-id-123"
  },
  body: JSON.stringify({
    subscriber_id: "ub77...",
    currency_code: "USD",
    amount: 5000 // $50.00 in minor units
  })
});
```

### Shell (Postpaid CDR Rating)
```bash
curl -X POST http://localhost:8085/v1/postpaid/rate \
  -H "Authorization: Bearer $TOKEN" \
  -d '{
    "subscriber_id": "sub-1",
    "usage_type": "DATA",
    "quantity": "1048576",
    "quantity_unit": "BYTES"
  }'
```

### How a postpaid charge is priced

The caller sends the usage, never the amount (`amount_minor_units` in the body is ignored). Rating reads, with the caller's own token:

- the account from customer-account (`CUSTOMER_ACCOUNT_URL`, default `http://customer-account:8081`): its `jurisdiction_code` and `data_residency_region` are recorded on the charge and the bill-cycle accumulation;
- the product and its price rules from the catalogue (`CATALOGUE_URL`, default `http://product-catalogue-commercial:8082`).

It picks the product's `USAGE_BASED` rule in force at `usage_occurred_at` for the usage currency, preferring a rule for the account's jurisdiction over one with no jurisdiction. The charge is `quantity / usage_unit_size x amount_minor_units`, rounded half up. The rule's id is recorded as the rating rule and the product's `tax_category` as the tax category. The caller therefore needs read access to the catalogue and to customer-account as well as `rating:write`.

| Outcome | Status |
|---|---|
| Product or account not found, or the account belongs to another customer | `404 NOT_FOUND` |
| No applicable rule, unit mismatch, rule without a unit, product without a tax category, account without a jurisdiction or region | `422 UNPRICEABLE_USAGE` |
| Quantity not a non-negative decimal | `400 INVALID_INPUT` |
| `usage_occurred_at` missing | `400 INVALID_INPUT` |
| Catalogue or customer-account refused the caller (no customer or catalogue read access) | `403 LOOKUP_FORBIDDEN` |
| Catalogue or customer-account unreachable | `503 LOOKUP_UNAVAILABLE` |

## 6. Events (Kafka)
- `rating.balance.updated.v1`: Triggered on any balance adjustment.
- `rating.usage.rated.v1`: Triggered when usage is successfully rated for billing.

## Permissions

A route that needs a permission answers `403 FORBIDDEN` when the token's `roles` claim lacks it. `GET` routes need `rating:read`; creating balance accounts, reserve, debit and postpaid rating need `rating:write`. A tenant admin (`role_tenant_admin`) or platform admin passes every check. A granted action pattern such as `rating:*` also passes. Matching uses identity-tenancy's rules (exact, `*`, or `prefix:*` on `:` boundaries), so a role whose name merely mentions the domain does not.
