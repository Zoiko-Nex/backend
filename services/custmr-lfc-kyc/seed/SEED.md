<<<<<<< HEAD
# custmr-lfc-kyc — Seed Data Guide

Baseline data for verifying KYC verification flows and lifecycle audit trails.

## 1. How to apply
```bash
psql $POSTGRES_DSN -f seed/seed.sql
```

## 2. Seeded Entities

### KYC Cases
- **Case ID**: `c0000000-0000-0000-0000-000000000001`
- **Customer**: `cu990000-0000-0000-0000-000000000001`
- **Status**: `APPROVED`
- **Level**: `BASIC`

### Documents
The following document is pre-associated with the approved case:
- **Document ID**: `d0000000-0000-0000-0000-000000000001`
- **Type**: `PASSPORT`
- **Storage Ref**: `s3://zoiko-kyc/p123.jpg`
- **Status**: `VERIFIED`

## 3. Verification Steps
You can use these IDs to test "Read" access immediately after seeding:
```bash
# Fetch the seeded case
curl -H "Authorization: Bearer $TOKEN" \
  http://localhost:8091/v1/kyc/cases/c0000000-0000-0000-0000-000000000001
```
=======
# custmr-lfc-kyc — Seed Data & Frontend Integration Guide

This folder seeds the database with one fully-formed, production-shaped tenant so
the frontend (and tests) can integrate against **real, deterministic data** — KYC
cases in every interesting state, identity documents, an immutable lifecycle audit
trail, and a couple of outbox events.

All IDs below are **fixed** and safe to hard-code in your frontend dev/test config.

> **Auth model (read this first).** custmr-lfc-kyc does **not** issue its own
> tokens. It verifies RS256 JWTs minted by **identity-tenancy** against that
> service's JWKS. The seed tenant/brand are deliberately the same ones an
> identity-tenancy admin token carries, and the customer IDs match the
> **customer-account** seed, so a token from identity-tenancy resolves to this
> data and the KYC view of a customer lines up with its master record. See §2.

---

## 1. How to apply the seed

The service talks to the database in `POSTGRES_DSN` (see `.env`). Apply, in order:

```bash
cd services/custmr-lfc-kyc

# 1. Make sure the schema exists (idempotent).
#    NOTE: in local dev this service shares the identity-tenancy database. Use a
#    dedicated migrations table so golang-migrate does not collide with other
#    services' schema_migrations version state (URL-encoded `&`):
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=kyc_schema_migrations" up

# 2. Apply the seed (idempotent — safe to re-run)
go run ./seed          # no psql needed; uses the pgx driver
# — or, if you have psql installed —
psql "$POSTGRES_DSN" -f seed/seed.sql
```

Then start **both** services and run the smoke test:

```bash
# identity-tenancy issues the tokens custmr-lfc-kyc verifies
cd services/identity-tenancy && go run ./cmd/server &          # HTTP :8080

# custmr-lfc-kyc must be told where the identity JWKS lives
cd services/custmr-lfc-kyc
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &   # HTTP :8091, gRPC :50059

bash ./scripts/smoke_test.sh       # exercises every endpoint, prints PASS/FAIL
```

---

## 2. Base URLs, headers & how auth resolves

| | |
|---|---|
| **REST base URL (dev)** | `http://localhost:8091` |
| **Identity service (token issuer)** | `http://localhost:8080` |
| **Auth header** | `Authorization: Bearer <access_token>` — token minted by identity-tenancy |
| **Correlation (optional)** | `X-Correlation-ID: <uuid>` — echoed back; auto-generated if omitted |

**Tenant is NOT a header here.** custmr-lfc-kyc reads `tenant_id` / `brand_id`
from the **JWT claims**, never from a request header or body (architecture rule).
identity-tenancy issues prefixed identifiers (`ten_…`, `brnd_…`); the gateway
strips the prefix so they cast to the bare UUIDs the tables use:

| JWT claim (from identity) | Resolved to (in custmr-lfc-kyc) |
|---|---|
| `tenant_id: ten_1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d` | `1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d` |
| `brand_id: brnd_9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c` | `9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c` |

The seed scopes every row to that tenant + brand.

---

## 3. How to get a token

There is no login endpoint on custmr-lfc-kyc. Mint an admin token from
identity-tenancy (no DB dependency, role `role_tenant_admin`):

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
# → { "access_token": "<JWT>", "refresh_token": "...", "expires_in": 900 }
```

> The token is valid for **15 minutes** and its `tenant_id` is the seed tenant.
> identity-tenancy regenerates its signing key on every restart, so re-mint after
> restarting it (custmr-lfc-kyc re-fetches the JWKS automatically).

---

## 4. Seeded data (tenant **Acme Telecom**, `1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d`)

### 4a. KYC cases

| Case | ID | Customer | Level | Status | Risk | Use for |
|---|---|---|---|---|---|---|
| Retail (approved) | `ca000001-0000-4000-8000-000000000001` | `cc000001-…0001` | `BASIC` | `APPROVED` | `LOW` (10) | Happy-path reads; expires in ~11 months. |
| Enterprise (in review) | `ca000002-0000-4000-8000-000000000002` | `cc000002-…0002` | `ENHANCED` | `IN_REVIEW` | `MEDIUM` (45) | `PATCH … APPROVE`/`REJECT`. |
| Fresh (draft) | `ca000003-0000-4000-8000-000000000003` | `cc000003-…0003` | `BASIC` | `DRAFT` | `MEDIUM` (50) | `PATCH … SUBMIT` → `START_REVIEW`. |

> Customer IDs match the **customer-account** seed (`cc000001` = retail/ACTIVE,
> `cc000002` = enterprise/DRAFT). `cc000003` is KYC-only.

### 4b. Documents

| Document | ID | Case | Type | Status |
|---|---|---|---|---|
| Passport | `d0000001-…0001` | `ca…0001` | `PASSPORT` | `VERIFIED` |
| Selfie | `d0000002-…0002` | `ca…0001` | `SELFIE` | `VERIFIED` |
| Company reg | `d0000003-…0003` | `ca…0002` | `COMPANY_REGISTRATION` | `UPLOADED` |
| Proof of address | `d0000004-…0004` | `ca…0002` | `PROOF_OF_ADDRESS` | `UPLOADED` |

### 4c. Lifecycle events (immutable audit trail — customer `cc000001`)

`CUSTOMER_CREATED → KYC_SUBMITTED → KYC_APPROVED → CUSTOMER_ACTIVATED`
(IDs `e0000001-…0001` … `e0000004-…0004`, most recent first when listed).

### 4d. Outbox events

| Event | ID | Status |
|---|---|---|
| `kyc.case.approved.v1` | `0b000001-…0001` | `PROCESSED` |
| `kyc.case.submitted.v1` | `0b000002-…0002` | `PENDING` |

---

## 5. Endpoint reference

Live Swagger UI: **http://localhost:8091/swagger**. All `/v1` routes require
`Authorization: Bearer <token>` (tenant comes from the JWT).

### KYC Cases
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/kyc/cases` | `{customer_id, verification_level?, brand_id?}` | `201` `KYCCase` |
| `GET /v1/kyc/cases` | — (`?limit&offset`) | `200` `{items:[…]}` |
| `GET /v1/kyc/cases/{id}` | — | `200` `KYCCase` · `404` |
| `PATCH /v1/kyc/cases/{id}` | `{action, …}` action ∈ `SUBMIT`,`START_REVIEW`,`APPROVE`,`REJECT`,`EXPIRE` | `200` · `422` |
| `GET /v1/kyc/customers/{customer_id}/case` | — | `200` most-recent `KYCCase` · `404` |

### Documents
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/kyc/documents` | `{case_id, customer_id, document_type, storage_ref, mime_type?, file_size_bytes?}` | `201` `KYCDocument` |
| `GET /v1/kyc/documents/{id}` | — | `200` `KYCDocument` · `404` |
| `PATCH /v1/kyc/documents/{id}` | `{action, reason?}` action ∈ `VERIFY`,`REJECT` | `200` · `422` |
| `GET /v1/kyc/cases/{case_id}/documents` | — | `200` `{items:[…]}` |

### Lifecycle
| Method & Path | Body | Success |
|---|---|---|
| `GET /v1/kyc/customers/{customer_id}/lifecycle` | — (`?limit&offset`) | `200` `{items:[…]}` (most recent first) |

---

## 6. Copy-paste examples

```bash
BASE=http://localhost:8091
IDENTITY=http://localhost:8080

# 1. Mint an admin token from identity-tenancy
TOKEN=$(curl -s -X POST $IDENTITY/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}' \
  | sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p')

# 2. Read the approved retail case
curl -s $BASE/v1/kyc/cases/ca000001-0000-4000-8000-000000000001 \
  -H "Authorization: Bearer $TOKEN"

# 3. List the documents on the enterprise case
curl -s $BASE/v1/kyc/cases/ca000002-0000-4000-8000-000000000002/documents \
  -H "Authorization: Bearer $TOKEN"

# 4. Drive the enterprise case to a decision (IN_REVIEW → APPROVED)
curl -s -X PATCH $BASE/v1/kyc/cases/ca000002-0000-4000-8000-000000000002 \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"action":"APPROVE","reviewed_by":"agent_demo","risk_score":20,"risk_level":"LOW"}'

# 5. Walk the draft case forward (DRAFT → SUBMITTED → IN_REVIEW)
curl -s -X PATCH $BASE/v1/kyc/cases/ca000003-0000-4000-8000-000000000003 \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"action":"SUBMIT","provider_ref":"JUMIO-DEMO","provider_name":"Jumio"}'

# 6. Read the customer's immutable lifecycle trail
curl -s $BASE/v1/kyc/customers/cc000001-0000-4000-8000-000000000001/lifecycle \
  -H "Authorization: Bearer $TOKEN"
```

---

## 7. Error envelope

Every error response uses the shape declared in the OpenAPI spec:

```json
{ "error": "BUSINESS_ERROR", "message": "invalid KYC state transition" }
```

Common codes: `INVALID_JSON` / `INVALID_ACTION` (`400`), `UNAUTHORIZED` (`401`),
`NOT_FOUND` (`404`), `BUSINESS_ERROR` (`422` — invalid lifecycle transition),
`INTERNAL_ERROR` (`500`).

---

## 8. Domain ownership & flow

This service **owns** KYC cases, identity documents and the immutable lifecycle
event log. It does **not** own the master Customer record — that belongs to
`customer-account`. When a case is **approved**, custmr-lfc-kyc emits a
`kyc.case.approved.v1` outbox event that `customer-account` consumes to transition
the customer to `ACTIVE`. Once a case is `APPROVED` it is **Class A** (immutable
regulatory truth) — corrections require a new case (see migration `000002`).

---

## 9. ⚠️ Production note

These IDs and storage references are **for development/testing only** — the
`storage_ref` values point at no real object store. Do not seed this data into any
production environment. Real records are created through the API.
>>>>>>> origin/main
