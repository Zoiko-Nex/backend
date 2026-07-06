# integration-ecosystem — Frontend API Integration Guide

Everything the frontend needs to integrate with the Integration Ecosystem service.
For seeded test data and per-endpoint bodies, see [`seed/SEED.md`](seed/SEED.md).
Live API docs: **http://localhost:8097/swagger**.

This service owns the **connector registry** (external provider adapters) and the
**dead-letter queue (DLQ)** for failed external deliveries (domain 18). Invariants:

- **Credentials live in Vault.** The API accepts and stores only a
  `vault_credential_path` — never a plaintext secret, key, or token.
- **Tenant from the token.** `tenant_id`/`brand_id` come from the JWT, never a
  header or body.
- **Ownership boundary.** This service does not own the business truth that flows
  through connectors — that belongs to the consuming domains.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8097` |
| Token issuer (identity-tenancy) | `http://localhost:8080` |
| Protocol | JSON over HTTP/1.1 |
| gRPC `:50067` | **Internal only — do NOT call from the browser.** |

---

## 2. Configuration

Env vars read by `internal/config/config.go`, `internal/delivery/http/jwt.go`
and `seed/main.go`. See [`.env.example`](.env.example) for a copyable
starting point — never commit real values from `.env`.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `HTTP_ADDR` | No | `:8097` | REST gateway bind address. |
| `GRPC_ADDR` | No | `:50067` | Internal gRPC bind address (do not expose publicly). |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `POSTGRES_DSN` | **Yes** | — | Connector registry / DLQ database DSN. No insecure default — service fails closed at boot if unset or if it uses `sslmode=disable` without `ALLOW_INSECURE_DB=true` (CLAUDE.md §15). |
| `ALLOW_INSECURE_DB` | No | `false` | Dev-only opt-in to allow `sslmode=disable` on `POSTGRES_DSN`. |
| `DATABASE_URL` | No | — | Fallback DSN read only by `seed/main.go` when `POSTGRES_DSN` is unset. |
| `IDENTITY_JWKS_URL` | No | `""` | JWKS endpoint of identity-tenancy used to verify RS256 JWTs. Empty triggers the self-signed dev fallback (see `ALLOW_DEV_JWT`). |
| `JWT_EXPECTED_ISSUER` | No | `""` | Optional expected `iss` claim check; empty = not validated. |
| `JWT_EXPECTED_AUDIENCE` | No | `""` | Optional expected `aud` claim check; empty = not validated. |
| `ALLOW_DEV_JWT` | No | `false` | Must be `true` to allow self-minted/self-trusted JWTs when `IDENTITY_JWKS_URL` is empty. Fails closed otherwise (auth-bypass guard) — local dev only. |
| `KAFKA_BROKERS` | No | `""` | Comma-separated Kafka broker list for the transactional outbox relay (P1-10). Empty disables publish + the optional Kafka health check. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No | `""` | OTLP HTTP trace exporter endpoint. Empty = traces print to stdout. |

---

## 3. Auth — federated, no login endpoint here

This service **verifies** RS256 JWTs issued by identity-tenancy against its JWKS
(`IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`, set on the backend).

| Header | When | Format |
|---|---|---|
| `Authorization: Bearer <token>` | Every route except `/health`, `/swagger*` | JWT from identity-tenancy |
| `X-Correlation-ID: <uuid>` | Optional | Echoed back; auto-generated if omitted |
| `Idempotency-Key: <key>` | Optional, on mutations | Replayed key → `409 IDEMPOTENCY_KEY_USED` |

Missing/invalid token → `401`. Mint a dev/admin token:

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
```

---

## 4. State machines

```
Connector:  DRAFT ──activate──▶ ACTIVE ──suspend──▶ SUSPENDED ──retire──▶ RETIRED
                                   ▲___________________│  (activate = reactivate)

DLQ record: PENDING ──reprocess──▶ REPROCESSED
                    ↘ write-off ──▶ WRITTEN_OFF
```

Reprocess and write-off are valid only from `PENDING`; any other transition → `422`.

---

## 5. Endpoints

All `/v1` routes require `Authorization: Bearer <token>`.

### Connectors
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/connectors` | `{connector_name, connector_type, provider_name, auth_type, vault_credential_path, brand_id?, data_residency_region?}` | `201 {connector_id}` (DRAFT) |
| `GET /v1/connectors` | `?connector_type&status` | `200 {connectors}` |
| `GET /v1/connectors/{id}` | — | `200` · `404` |
| `POST /v1/connectors/{id}/activate` | — | `200` ACTIVE · `422` |
| `POST /v1/connectors/{id}/suspend` | `{reason?}` | `200` SUSPENDED · `422` |
| `POST /v1/connectors/{id}/retire` | — | `200` RETIRED · `422` |

`connector_type` ∈ `TAX_PROVIDER`, `PAYMENT_GATEWAY`, `MOBILE_MONEY`,
`ILD_CARRIER`, `ESIM_RSP`, `KYC_VENDOR`, `ROAMING_CLEARING`, `DEVICE_PROTECTION`,
`CRM`, `ERP`, `ANALYTICS`. `auth_type` ∈ `OAUTH2_CLIENT_CREDENTIALS`, `API_KEY`,
`MTLS`, `HMAC`.

### DLQ
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/dlq` | `{connector_id, event_type, payload_json, failure_reason}` | `201 {dlq_id}` (PENDING) |
| `GET /v1/dlq` | — | `200 {records}` (pending) |
| `GET /v1/dlq/{id}` | — | `200` · `404` |
| `POST /v1/dlq/{id}/reprocess` | — | `200` REPROCESSED · `422` |
| `POST /v1/dlq/{id}/write-off` | — | `200` WRITTEN_OFF · `422` |

---

## 6. Error envelope

```json
{ "code": "VALIDATION_ERROR", "message": "invalid connector state transition", "details": {}, "correlation_id": "…", "retryable": false }
```

| HTTP | `code` | Meaning |
|---|---|---|
| `400` | `INVALID_INPUT` | Malformed body. |
| `401` | `UNAUTHORIZED` | Missing/invalid token. |
| `404` | `NOT_FOUND` | No such connector / DLQ record. |
| `409` | `IDEMPOTENCY_KEY_USED` | Replayed `Idempotency-Key`. |
| `422` | `VALIDATION_ERROR` | Invalid transition or validation failure (e.g. unknown connector_type, missing vault path). |
| `500` | `INTERNAL_ERROR` | Unexpected fault (`retryable: true`). |

---

## 7. Quick verification

```bash
bash ./scripts/smoke_test.sh    # expect: ✔ All N endpoint checks passed.
```

See [`seed/SEED.md`](seed/SEED.md) for fixed IDs and copy-paste curl examples.
