# identity-tenancy — Seed Data & Frontend Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

This folder seeds the database with one fully-formed, production-shaped tenant so
the frontend (and tests) can integrate against **real, deterministic data** —
real bcrypt-hashed passwords, real RBAC, a real OAuth machine client.

All IDs below are **fixed** and safe to hard-code in your frontend dev/test config.

---

## 1. How to apply the seed

The service talks to the database in `POSTGRES_DSN` (see `.env`). Apply, in order:

```bash
cd services/identity-tenancy

# 1. Make sure the schema exists (idempotent)
migrate -path migrations -database "$POSTGRES_DSN" up

# 2. Apply the seed (idempotent — safe to re-run)
go run ./seed          # no psql needed; uses the pgx driver
# — or, if you have psql installed —
psql "$POSTGRES_DSN" -f seed/seed.sql
```

Then start the service and run the smoke test to confirm everything is green:

```bash
go run ./cmd/server &              # HTTP :8080, gRPC :50051
bash ./scripts/smoke_test.sh       # exercises every endpoint, prints PASS/FAIL
```

---

## 2. Base URLs & required headers

| | |
|---|---|
| **REST base URL (dev)** | `http://localhost:8080` |
| **Auth header** | `Authorization: Bearer <access_token>` (protected routes) |
| **Tenant header** | `X-Tenant-ID: 1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d` (tenant-scoped routes) |
| **Brand header (optional)** | `X-Brand-ID: b1a2b3c4-d5e6-47a8-89c0-d1e2f3a4b5c6` |
| **Correlation (optional)** | `X-Correlation-ID: <uuid>` — echoed back; auto-generated if omitted |

> The `X-Tenant-ID` value **must be a UUID** — it is cast to `::uuid` server-side.

---

## 3. Seeded credentials

### 3a. Human users (tenant: **Acme Telecom**, `1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d`)

| Purpose | Email | Password | Behavior |
|---|---|---|---|
| **Primary login** | `admin@acme.com` | `SecurePassword123` | Logs in directly → `200` + tokens. Use this for the happy path. |
| **MFA demo** | `engineer@acme.com` | `SecurePassword123` | Triggers a step-up challenge → `401 MFA_REQUIRED`. Complete it via `POST /v1/sessions/mfa` with code `123456` or `564890`. |

User IDs:
- `admin@acme.com` → `11111111-1111-4111-8111-111111111111`
- `engineer@acme.com` → `9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d`

### 3b. Machine identity (OAuth2 client credentials)

| Field | Value |
|---|---|
| `client_id` | `svc_billing_worker` |
| `client_secret` | `ClientSecret456` |
| Granted scopes | `billing:read`, `billing:write` |
| Service account ID | `55555555-5555-4555-8555-555555555555` |

### 3c. RBAC / groups

| Entity | ID | Notes |
|---|---|---|
| Brand | `b1a2b3c4-d5e6-47a8-89c0-d1e2f3a4b5c6` | "Acme Mobile" (`acme-mobile`) |
| Role | `d1111111-1111-4111-8111-111111111111` | `tenant_admin` |
| Permission catalog | `e1111111-...` – `eaaaaaaa-...` | 11 rows — full enforced action catalog, see `GET /v1/permissions` |
| Permission catalog (migration) | `e6800000-0000-4068-8068-000000000068` | `orders:fulfil_manual`, added by migration 000017 (not by this seed), for order-management-provisioning's manual fulfilment queue |
| Access policy | `a1111111-1111-4111-8111-111111111111` | allow `*` on `*` for admin user |
| **Group** | `33333333-3333-4333-8333-333333333333` | `finance_operators` — use this for member-management calls |

### 3d. MVNO tenants (development only)

Zoiko Mobile USA and DriverX Mobile hold separate T-Mobile partner accounts, so
each is its own tenant. integration-ecosystem seeds one Nexus connector in each
(see its `SEED.md`). No users or clients are seeded for them.

| Tenant | Tenant ID | Brand ID | Brand code |
|---|---|---|---|
| Zoiko Mobile USA (dev) | `a1000000-0000-4000-8000-000000000001` | `b2000000-0000-4000-8000-000000000001` | `zoiko-mobile-usa` |
| DriverX Mobile (dev) | `a1000000-0000-4000-8000-000000000002` | `b2000000-0000-4000-8000-000000000002` | `driverx-mobile` |

---

## 4. Endpoint reference (what the frontend integrates)

All request/response bodies are also documented in the live Swagger UI:
**http://localhost:8080/swagger**

### Authentication
| Method & Path | Auth | Body | Success |
|---|---|---|---|
| `POST /v1/sessions` | `X-Tenant-ID` | `{email, password, device_fingerprint?}` | `200` `{access_token, refresh_token, session_id, expires_in}` |
| `POST /v1/sessions/mfa` | — | `{step_up_token, mfa_code}` | `200` `{access_token, refresh_token, session_id}` |
| `POST /v1/sessions/refresh` | — | `{refresh_token}` | `200` `{access_token, refresh_token, expires_in}` |
| `GET /v1/sessions` | Bearer | — | `200` `{sessions:[…]}` |

### Tenant & user administration
| Method & Path | Auth | Body | Success |
|---|---|---|---|
| `POST /v1/tenants` | Bearer | `{name, domain_suffix, brand_name, brand_code}` | `201` `{tenant_id, brand_id, status}` |
| `POST /v1/users` | Bearer + `X-Tenant-ID` | `{email, full_name, brand_id}` | `201` `{user_id, email, status}` |
| `GET /v1/users` | Bearer + `X-Tenant-ID` | — | `200` `{users:[…], next_page_token}` |

### Authorization
| Method & Path | Auth | Body | Success |
|---|---|---|---|
| `POST /v1/roles` | Bearer + `X-Tenant-ID` | `{name, description}` | `201` `{role_id, name}` |
| `POST /v1/policies` | Bearer + `X-Tenant-ID` | `{subject_id (uuid), subject_type, rules:[{effect,action,resource}]}` | `201` `{policy_id, status}` |
| `POST /v1/groups/{id}/members` | Bearer | `{user_id (uuid)}` | `200` `{group_id, user_id, status}` · `404` if the group doesn't exist |

### OAuth2 / OIDC (federation)
| Method & Path | Notes |
|---|---|
| `GET /.well-known/openid-configuration` | OIDC discovery document |
| `GET /oauth/v1/jwks` | Public keys to verify issued JWTs |
| `GET /oauth/v1/authorize` | `?redirect_uri=…&state=…` → `302` back with `?code=…` |
| `POST /oauth/v1/token` | `grant_type=authorization_code` (human) or `client_credentials` (machine, form-encoded) |

> **Note on signing keys:** the service generates its RS256 key pair fresh on every
> startup. Tokens do **not** survive a restart, and `GET /oauth/v1/jwks` reflects
> the *current* run's public key. Always verify against the live JWKS endpoint.

---

## 5. Copy-paste examples

```bash
BASE=http://localhost:8080
TENANT=1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d

# 1. Log in (human) and capture the access token
TOKEN=$(curl -s -X POST $BASE/v1/sessions \
  -H "X-Tenant-ID: $TENANT" -H 'Content-Type: application/json' \
  -d '{"email":"admin@acme.com","password":"SecurePassword123"}' \
  | sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p')

# 2. Call a protected, tenant-scoped endpoint
curl -s $BASE/v1/users -H "Authorization: Bearer $TOKEN" -H "X-Tenant-ID: $TENANT"

# 3. Machine-to-machine token (form-encoded)
curl -s -X POST $BASE/oauth/v1/token \
  --data-urlencode grant_type=client_credentials \
  --data-urlencode client_id=svc_billing_worker \
  --data-urlencode client_secret=ClientSecret456

# 4. Add a member to the seeded group
curl -s -X POST $BASE/v1/groups/33333333-3333-4333-8333-333333333333/members \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"user_id":"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"}'
```

---

## 6. Error envelope

Every error response uses a consistent shape the frontend can rely on:

```json
{
  "code": "UNAUTHORIZED",
  "message": "Invalid email or password.",
  "details": {},
  "correlation_id": "f1e2d3c4-…",
  "retryable": false
}
```

`retryable` is `true` only for transient server faults (`INTERNAL_ERROR`,
`PROVIDER_TIMEOUT`). Common codes: `INVALID_REQUEST`/`BAD_REQUEST` (`400`),
`UNAUTHORIZED` (`401`), `NOT_FOUND` (`404`), `ACCOUNT_LOCKED` (`423`),
`INTERNAL_ERROR` (`500`).

---

## 7. ⚠️ Production note

These credentials are **for development/testing only**. Do not seed
`SecurePassword123` / `ClientSecret456` into any production environment. For
real deployments, provision tenants and users through the API and store secrets
in your secrets manager.
