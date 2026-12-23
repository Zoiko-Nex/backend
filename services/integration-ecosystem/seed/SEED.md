# integration-ecosystem — Seed Data & Frontend Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Seeds one tenant (Acme Telecom) with a connector registry across provider types
and a few DLQ records, so the frontend and tests integrate against **real,
deterministic data**. All IDs below are **fixed**.

> **Auth model.** integration-ecosystem does **not** issue tokens. It verifies
> RS256 JWTs minted by **identity-tenancy** against that service's JWKS. The seed
> tenant/brand match an identity-tenancy admin token.
>
> **Credentials are Vault paths, never secrets** (AI Build Contract) — the seed
> stores only `vault_credential_path` values that point at no real vault entries.

---

## 1. How to apply the seed

```bash
cd services/integration-ecosystem

migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=integration_schema_migrations" up

go run ./seed          # no psql needed; uses the pgx driver
# — or —
psql "$POSTGRES_DSN" -f seed/seed.sql
```

Then start both services and run the smoke test:

```bash
cd services/identity-tenancy && go run ./cmd/server &              # HTTP :8080
cd services/integration-ecosystem
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &   # HTTP :8097, gRPC :50067
bash ./scripts/smoke_test.sh
```

---

## 2. Base URLs, headers & auth

| | |
|---|---|
| **REST base URL (dev)** | `http://localhost:8097` |
| **Identity service (token issuer)** | `http://localhost:8080` |
| **Auth header** | `Authorization: Bearer <access_token>` |
| **Correlation (optional)** | `X-Correlation-ID: <uuid>` — echoed back |
| **Idempotency (optional, mutations)** | `Idempotency-Key: <key>` — replay returns `409` |

**Tenant is NOT a header.** It is read from the JWT claims (`ten_…`/`brnd_…`
prefixes stripped to bare UUIDs). Mint an admin token:

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
```

---

## 3. Seeded data (tenant **Acme Telecom**, `1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d`)

### Connectors
| Connector | ID | Type | Status | Use for |
|---|---|---|---|---|
| Stripe | `c1000000-…0001` | `PAYMENT_GATEWAY` | `ACTIVE` | Reads; `suspend` → `retire`. |
| M-Pesa | `c1000000-…0002` | `MOBILE_MONEY` | `ACTIVE` | Reads. |
| Onfido | `c1000000-…0003` | `KYC_VENDOR` | `DRAFT` | `activate`. |
| Partner ILD | `c1000000-…0004` | `ILD_CARRIER` | `SUSPENDED` | `activate` (reactivate) or `retire`. |

### DLQ records
| Record | ID | Connector | Status |
|---|---|---|---|
| Payment webhook | `d1000000-…0001` | Stripe | `PENDING` (reprocess / write-off) |
| M-Pesa callback | `d1000000-…0002` | M-Pesa | `PENDING` |
| Refund webhook | `d1000000-…0003` | Stripe | `WRITTEN_OFF` |

> Connector lifecycle: `DRAFT → ACTIVE → SUSPENDED → RETIRED` (SUSPENDED can
> reactivate to ACTIVE). DLQ: `PENDING → REPROCESSED | WRITTEN_OFF`.

### Nexus (T-Mobile US) — one connector per MVNO tenant

Zoiko Mobile USA and DriverX Mobile hold separate T-Mobile partner accounts, so
each has its own tenant (seeded by identity-tenancy), Nexus connector and
`DEDICATED_TENANT` sandbox connection. Nothing is shared between them: the
credential path is the one the service derives for that tenant and connector,
and plan, feature and status mappings are registered per connector, so a mapping
created for one cannot resolve for the other.

| Tenant | Tenant ID | Connector | Connection |
|---|---|---|---|
| Zoiko Mobile USA | `a1000000-…0001` | `c1000000-…0005` | `e1000000-…0005` |
| DriverX Mobile | `a1000000-…0002` | `c1000000-…0006` | `e1000000-…0006` |

Credential path: `zoikonex/tenants/<tenant>/connectors/<connector>/sandbox`.
No credential rows, mappings or result codes are seeded: submit a credential
through `POST /v1/connectors/{id}/credentials` and register mappings through the
mapping API. Nothing here points at a real secret.

Seed rows are inserted with `ON CONFLICT DO NOTHING`, so a development database
seeded before this split keeps both connectors in the Acme tenant. Recreate the
development database to pick it up; never apply the seed to a shared or
production database (the runner refuses unless `APP_ENV` is a dev/test value).

---

## 4. Endpoint reference

Live Swagger UI: **http://localhost:8097/swagger**. All `/v1` routes require a Bearer token.

### Connectors
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/connectors` | `{connector_name, connector_type, provider_name, auth_type, vault_credential_path}` | `201 {connector_id}` (DRAFT) |
| `GET /v1/connectors` | `?connector_type&status` | `200 {connectors}` |
| `GET /v1/connectors/{id}` | — | `200` · `404` |
| `POST /v1/connectors/{id}/activate` | — | `200` ACTIVE · `422` |
| `POST /v1/connectors/{id}/suspend` | `{reason?}` | `200` SUSPENDED · `422` |
| `POST /v1/connectors/{id}/retire` | — | `200` RETIRED · `422` |

### DLQ
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/dlq` | `{connector_id, event_type, payload_json, failure_reason}` | `201 {dlq_id}` |
| `GET /v1/dlq` | — | `200 {records}` (pending) |
| `GET /v1/dlq/{id}` | — | `200` · `404` |
| `POST /v1/dlq/{id}/reprocess` | — | `200` REPROCESSED · `422` |
| `POST /v1/dlq/{id}/write-off` | — | `200` WRITTEN_OFF · `422` |

---

## 5. Copy-paste examples

```bash
BASE=http://localhost:8097
IDENTITY=http://localhost:8080
TOKEN=$(curl -s -X POST $IDENTITY/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}' \
  | sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p')

# Activate the DRAFT Onfido connector
curl -s -X POST $BASE/v1/connectors/c1000000-0000-4000-8000-000000000003/activate \
  -H "Authorization: Bearer $TOKEN"

# Register a new connector
curl -s -X POST $BASE/v1/connectors -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"connector_name":"Avalara Tax","connector_type":"TAX_PROVIDER","provider_name":"avalara.com","auth_type":"API_KEY","vault_credential_path":"secret/integration/avalara/api-key"}'

# Reprocess a pending DLQ record
curl -s -X POST $BASE/v1/dlq/d1000000-0000-4000-8000-000000000001/reprocess \
  -H "Authorization: Bearer $TOKEN"
```

---

## 6. Error envelope

```json
{ "code": "VALIDATION_ERROR", "message": "invalid connector state transition", "correlation_id": "…", "retryable": false }
```

Codes: `INVALID_INPUT` (`400`), `UNAUTHORIZED` (`401`), `NOT_FOUND` (`404`),
`VALIDATION_ERROR` (`422` — invalid transition / validation), `IDEMPOTENCY_KEY_USED`
(`409`), `INTERNAL_ERROR` (`500`).

---

## 7. Domain ownership

This service owns the connector registry and DLQ/integration job state (Class B).
It does **not** own the business truth that flows through connectors — that
belongs to the consuming domains. Provider secrets live in Vault; only the
`vault_credential_path` is persisted here.

---

## 8. ⚠️ Production note

These IDs and Vault paths are **for development/testing only**. Do not seed into
production.
