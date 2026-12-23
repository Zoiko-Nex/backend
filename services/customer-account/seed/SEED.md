# customer-account — Seed Data & Frontend Integration Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

This folder seeds the database with one fully-formed, production-shaped tenant so
the frontend (and tests) can integrate against **real, deterministic data** — a
full **Party → Customer → Account** graph with vaulted PII references, exact-money
credit limits, contacts, addresses, a customer relationship and preferences.

All IDs below are **fixed** and safe to hard-code in your frontend dev/test config.

> **Auth model (read this first).** customer-account does **not** issue its own
> tokens. It verifies RS256 JWTs minted by **identity-tenancy** against that
> service's JWKS. The seed tenant/brand are deliberately the same ones an
> identity-tenancy admin token carries, so a token from identity-tenancy resolves
> to this seeded data. See §2.

---

## 1. How to apply the seed

The service talks to the database in `POSTGRES_DSN` (see `.env`). Apply, in order:

```bash
cd services/customer-account

# 1. Make sure the schema exists (idempotent). Migration 000003 drops raw PII —
#    only run it after the vault back-fill; for a fresh dev DB it's safe.
#
#    NOTE: in local dev this service shares the identity-tenancy database. Use a
#    dedicated migrations table so golang-migrate does not collide with
#    identity-tenancy's `schema_migrations` version state. Append the option to
#    the DSN (URL-encoded `&`):
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=customer_schema_migrations" up

# 2. Apply the seed (idempotent — safe to re-run)
go run ./seed          # no psql needed; uses the pgx driver
# — or, if you have psql installed —
psql "$POSTGRES_DSN" -f seed/seed.sql
```

Then start **both** services and run the smoke test:

```bash
# identity-tenancy issues the tokens customer-account verifies
cd services/identity-tenancy && go run ./cmd/server &          # HTTP :8080

# customer-account must be told where the identity JWKS lives
cd services/customer-account
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &   # HTTP :8081, gRPC :50052

bash ./scripts/smoke_test.sh       # exercises every endpoint, prints PASS/FAIL
```

---

## 2. Base URLs, headers & how auth resolves

| | |
|---|---|
| **REST base URL (dev)** | `http://localhost:8081` |
| **Identity service (token issuer)** | `http://localhost:8080` |
| **Auth header** | `Authorization: Bearer <access_token>` — token minted by identity-tenancy |
| **Correlation (optional)** | `X-Correlation-ID: <uuid>` — echoed back; auto-generated if omitted |

**Tenant is NOT a header here.** customer-account reads `tenant_id` / `brand_id`
from the **JWT claims**, never from a request header or body (architecture rule).
identity-tenancy issues prefixed identifiers (`ten_…`, `brnd_…`); the gateway
strips the prefix so they cast to the bare UUIDs the tables use:

| JWT claim (from identity) | Resolved to (in customer-account) |
|---|---|
| `tenant_id: ten_1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d` | `1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d` |
| `brand_id: brnd_9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c` | `9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c` |

The seed scopes every row to that tenant + brand.

---

## 3. How to get a token

There is no login endpoint on customer-account. Mint an admin token from
identity-tenancy (no DB dependency, role `role_tenant_admin`):

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
# → { "access_token": "<JWT>", "refresh_token": "...", "expires_in": 900 }
```

> The token is valid for **15 minutes** and its `tenant_id` is the seed tenant.
> identity-tenancy regenerates its signing key on every restart, so re-mint after
> restarting it (and customer-account re-fetches the JWKS automatically).

---

## 4. Seeded data (tenant **Acme Telecom**, `1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d`)

### 4a. Parties — PII is vaulted (ZN-ADR-013)

`customer.parties` holds **no raw names/DOB** — only an opaque `pii_token` UUID
that references the identity-tenancy PII vault. The API returns `pii_token`, never
plaintext PII.

| Party | ID | Type | `pii_token` (vault ref) |
|---|---|---|---|
| Individual subscriber | `aa000001-0000-4000-8000-000000000001` | `INDIVIDUAL` | `f1110001-0000-4000-8000-000000000001` |
| Business entity | `aa000002-0000-4000-8000-000000000002` | `BUSINESS` | `f1110002-0000-4000-8000-000000000002` |

### 4b. Customers

| Customer | ID | Type | Lifecycle | KYC | Use for |
|---|---|---|---|---|---|
| Retail (premium) | `cc000001-0000-4000-8000-000000000001` | `RETAIL` | `ACTIVE` | `APPROVED` | Happy-path reads. |
| Enterprise (mid-market) | `cc000002-0000-4000-8000-000000000002` | `ENTERPRISE` | `DRAFT` | `PENDING` | Lifecycle actions: `SUBMIT_KYC` → `ACTIVATE` → `SUSPEND` → `TERMINATE`. |

### 4c. Accounts — exact money (ZN-ADR-011: integer minor units + currency)

| Account | ID | Number | Type | Status | Credit limit |
|---|---|---|---|---|---|
| Retail | `ac000001-0000-4000-8000-000000000001` | `ACC-1001` | `RETAIL` | `ACTIVE` | `50000` minor = **$500.00 USD** |
| Enterprise (parent) | `ac000002-0000-4000-8000-000000000002` | `ACC-2001` | `ENTERPRISE` | `ACTIVE` | `25000000` minor = **$250,000.00 USD** |
| Enterprise dept (child of `ACC-2001`) | `ac000003-0000-4000-8000-000000000003` | `ACC-2001-DEPT-A` | `DEPARTMENT` | `ACTIVE` | `1000000` minor = **$10,000.00 USD** |

> Never read/write a float for money. `credit_limit_minor_units` is an integer;
> divide by 100 (for 2-decimal currencies) only at display time.

### 4d. Contacts, addresses, relationship, preferences

| Entity | ID / key | Notes |
|---|---|---|
| Contact (email, primary) | `cd000001-…0001` | `subscriber@example.com` on the individual party |
| Contact (mobile) | `cd000002-…0002` | `+14155550101` |
| Contact (enterprise email) | `cd000003-…0003` | `billing@acme-enterprise.example` |
| Address (billing) | `ad000001-…0001` | San Francisco, CA |
| Address (business) | `ad000002-…0002` | New York, NY |
| Relationship | `ce000001-…0001` | enterprise `EMPLOYEE` → retail customer |
| Preference | `(cc…0001, communication_channel)` → `EMAIL` | + `invoice_format=PDF` |

---

## 5. Endpoint reference

Live Swagger UI: **http://localhost:8081/swagger**. All routes below require
`Authorization: Bearer <token>` (tenant comes from the JWT).

### Party
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/parties` | `{party_type, pii_token, data_residency_region?, jurisdiction_code?}` | `201` `{party_id, party_type, status, created_at}` |
| `GET /v1/parties/{id}` | — | `200` `{party_id, party_type, pii_token, status, …}` · `404` |
| `PATCH /v1/parties/{id}` | `{pii_token}` (rotate vault ref) | `200` `{party_id, updated_at}` |

### Customer
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/customers` | `{party_id, customer_type, segment?}` | `201` `{customer_id, lifecycle_status, kyc_status, …}` |
| `GET /v1/customers/{id}` | — | `200` full customer · `404` |
| `PATCH /v1/customers/{id}` | `{action, reason?}` action ∈ `SUBMIT_KYC`,`ACTIVATE`,`SUSPEND`,`TERMINATE` | `200` · `422` invalid transition |
| `GET /v1/customers/{id}/accounts` | — | `200` `{accounts:[…]}` |

### Account
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/accounts` | `{customer_id, account_number, account_type, currency_code?, credit_limit_minor_units?, credit_limit_currency_code?, parent_account_id?}` | `201` |
| `GET /v1/accounts/{id}` | — | `200` full account (incl. `credit_limit_minor_units`) · `404` |
| `PATCH /v1/accounts/{id}` | `{action, reason?}` action ∈ `ACTIVATE`,`SUSPEND`,`CLOSE` | `200` · `422` invalid transition |

---

## 6. Copy-paste examples

```bash
BASE=http://localhost:8081
IDENTITY=http://localhost:8080

# 1. Mint an admin token from identity-tenancy
TOKEN=$(curl -s -X POST $IDENTITY/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}' \
  | sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p')

# 2. Read the seeded retail customer
curl -s $BASE/v1/customers/cc000001-0000-4000-8000-000000000001 \
  -H "Authorization: Bearer $TOKEN"

# 3. List the enterprise customer's accounts (parent + child)
curl -s $BASE/v1/customers/cc000002-0000-4000-8000-000000000002/accounts \
  -H "Authorization: Bearer $TOKEN"

# 4. Create a party (PII already stored in the vault → pass the token)
curl -s -X POST $BASE/v1/parties -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"party_type":"INDIVIDUAL","pii_token":"f2220099-0000-4000-8000-000000000099","jurisdiction_code":"US-CA"}'

# 5. Open an account with an exact-money credit limit ($250.00)
curl -s -X POST $BASE/v1/accounts -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"customer_id":"cc000001-0000-4000-8000-000000000001","account_number":"ACC-DEMO-1","account_type":"RETAIL","currency_code":"USD","credit_limit_minor_units":25000}'
```

---

## 7. Error envelope

Every error response uses a consistent shape the frontend can rely on:

```json
{
  "code": "INVALID_INPUT",
  "message": "pii_token is required — store PII in the vault first (ZN-ADR-013).",
  "details": {},
  "correlation_id": "f1e2d3c4-…",
  "retryable": false
}
```

`retryable` is `true` only for transient faults (`INTERNAL_ERROR`,
`PROVIDER_TIMEOUT`). Common codes: `INVALID_INPUT` (`400`), `UNAUTHORIZED`
(`401`), `NOT_FOUND`-shaped `INVALID_INPUT` (`404`), invalid lifecycle transition
(`422`), `INTERNAL_ERROR` (`500`).

---

## 8. ⚠️ Production note

These IDs and the `pii_token` values are **for development/testing only** — the
vault tokens point at no real vault entries. Do not seed this data into any
production environment. Real records are created through the API, with PII stored
in the identity-tenancy vault first and only the returned token persisted here.
