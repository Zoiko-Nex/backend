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
- **Idempotency**: `Idempotency-Key` is mandatory for OCS mutations to prevent double-charging.
- **Tenant Isolation**: `tenant_id` is extracted from the JWT. **No `X-Tenant-Id` header required.**

### Required Scopes:
- `scope_rating_admin`: Balance account management.
- `scope_rating_ocs`: Real-time reservation/debit cycle.
- `scope_rating_internal`: CDR rating for mediation service.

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
| `POST` | `/v1/balance-accounts` | `rating_admin` | Create OCS account for subscriber |
| `POST` | `/v1/prepaid/reserve` | `rating_ocs` | Ccr-Initial. Locks funds. |
| `POST` | `/v1/prepaid/debit` | `rating_ocs` | Ccr-Terminate. Captures funds. |
| `POST` | `/v1/postpaid/rate` | `rating_internal` | Rate a CDR from mediation |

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
    "quantity_unit": "BYTES",
    "amount_minor_units": 100
  }'
```

## 6. Events (Kafka)
- `rating.balance.updated.v1`: Triggered on any balance adjustment.
- `rating.usage.rated.v1`: Triggered when usage is successfully rated for billing.
