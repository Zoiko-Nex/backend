# custmr-lfc-kyc — Frontend API Integration Guide

Everything the frontend needs to integrate with the Customer Lifecycle & KYC
service. For seeded test data and per-endpoint request/response bodies, see
[`seed/SEED.md`](seed/SEED.md). Live API docs: **http://localhost:8091/swagger**.

This service owns **KYC cases**, **identity documents**, and the **immutable
customer lifecycle audit trail**. It does **not** own the master Customer record —
that belongs to `customer-account`. Three platform invariants the frontend must
respect:

- **Domain ownership.** This service is the source of truth for KYC verification
  state. When a case is **approved** it emits `kyc.case.approved.v1`, which
  `customer-account` consumes to move the customer to `ACTIVE`. The frontend never
  flips a customer to active directly — it approves the KYC case.
- **Class A immutability.** Once a case is `APPROVED`, the record is regulatory
  truth and immutable; corrections require a new case (ZN-ADR-009, migration 000002).
- **ZN-ADR auth — Tenant from the token.** `tenant_id`/`brand_id` come from the
  JWT, never from a header or body.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8091` |
| Token issuer (identity-tenancy) | `http://localhost:8080` |
| Protocol | JSON over HTTP/1.1 |
| gRPC `:50059` | **Internal service-to-service only — do NOT call from the browser.** |

> The frontend talks **only** to the REST gateway on `:8091`. Ignore gRPC.

---

## 2. Configuration

Environment variables read by `internal/config/config.go`. See `.env.example`
for placeholder values and rationale.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `GRPC_ADDR` | No | `:50059` | Internal gRPC listen address (service-to-service, mTLS). |
| `HTTP_ADDR` | No | `:8091` | REST gateway listen address. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `POSTGRES_DSN` | **Yes** | — | PostgreSQL connection string. Boot fails closed if missing or insecure (no `sslmode=require`/`verify-full`) unless `ALLOW_INSECURE_DB=true`. |
| `ALLOW_INSECURE_DB` | No | `false` | Dev-only override permitting `sslmode=disable`. Never set in shared/staging/production. |
| `IDENTITY_JWKS_URL` | No | *(empty)* | JWKS endpoint of identity-tenancy for verifying RS256 JWTs. Empty falls back to a self-generated dev key — identity-issued tokens will not verify. |
| `KAFKA_BROKERS` | No | *(empty)* | Comma-separated Kafka broker list for the transactional outbox relay. |

---

## 3. Auth — federated, no login endpoint here

custmr-lfc-kyc does **not** authenticate users. It **verifies** RS256 JWTs issued
by identity-tenancy against that service's JWKS
(`IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`, configured on the
backend). Your flow:

```
  ┌─ identity-tenancy ───────────────────────────────────────────────┐
  │ POST /v1/sessions  (email+pwd, X-Tenant-ID)  → access_token       │
  │   …or POST /oauth/v1/token (machine / dev)   → access_token       │
  └───────────────────────────────────────────────────────────────────┘
                         │  Bearer <access_token>
                         ▼
  ┌─ custmr-lfc-kyc ─────────────────────────────────────────────────┐
  │ Authorization: Bearer <token>  →  tenant/brand read from claims   │
  └───────────────────────────────────────────────────────────────────┘
```

| Header | When | Format |
|---|---|---|
| `Authorization: Bearer <token>` | Every route except `/health`, `/swagger*` | JWT from identity-tenancy |
| `X-Correlation-ID: <uuid>` | Optional | Echoed back in the response; auto-generated if omitted. **Log it.** |

> **No `X-Tenant-ID` header.** The tenant is bound to the token. A missing or
> invalid token → `401`; a token whose roles don't include a KYC scope (or a
> tenant/platform admin role) → `403`.

Mint a dev/admin token (no DB dependency, `role_tenant_admin`):

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
```

---

## 4. State machines

```
KYC case:   DRAFT ──SUBMIT──▶ SUBMITTED ──START_REVIEW──▶ IN_REVIEW ──APPROVE──▶ APPROVED ──EXPIRE──▶ EXPIRED
                                   │                            │
                                   └──────────── REJECT ────────┴──▶ REJECTED

Document:   UPLOADED ──VERIFY──▶ VERIFIED
                     └─REJECT──▶ REJECTED
```

`APPROVE` is valid from `IN_REVIEW` **or** `SUBMITTED`; `REJECT` likewise. Any
other transition returns `422 BUSINESS_ERROR`.

---

## 5. Endpoints

All `/v1` routes require `Authorization: Bearer <token>`.

### Dev token (local/dev only)
| Method & Path | Auth | Body | Success |
|---|---|---|---|
| `POST /dev/token` | None | `{tenant_id?, scopes?}` | `200 {"token":"dev-token-for-<tenant_id>"}` |

Convenience endpoint for local development and smoke testing — mints an opaque
`dev-token-for-<tenant_id>` string accepted by `TenantContextMiddleware`
(see §3) without calling identity-tenancy. It performs no signature
verification and grants no real claims/scopes; it must be disabled or gated
behind a non-production build/flag before this service is exposed outside a
local/dev environment. Prefer the identity-tenancy `/oauth/v1/token` flow (§3)
for anything that needs real RS256 claims or role/scope enforcement.

### KYC Cases
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/kyc/cases` | `{customer_id, verification_level?, brand_id?}` | `201` `KYCCase` (status `DRAFT`) |
| `GET /v1/kyc/cases` | `?limit&offset` | `200` `{items:[KYCCase]}` |
| `GET /v1/kyc/cases/{id}` | — | `200` `KYCCase` · `404` |
| `PATCH /v1/kyc/cases/{id}` | `{action, …}` | `200` `KYCCase` · `400` bad action · `422` invalid transition |
| `GET /v1/kyc/customers/{customer_id}/case` | — | `200` most-recent `KYCCase` · `404` |

`PATCH` actions and their required fields:

| action | from → to | required fields | side effect |
|---|---|---|---|
| `SUBMIT` | `DRAFT` → `SUBMITTED` | `provider_ref`, `provider_name` | — |
| `START_REVIEW` | `SUBMITTED` → `IN_REVIEW` | — | — |
| `APPROVE` | `IN_REVIEW`/`SUBMITTED` → `APPROVED` | `risk_score` (0–100), `risk_level` | emits `kyc.case.approved.v1`; writes `KYC_APPROVED` lifecycle event |
| `REJECT` | `IN_REVIEW`/`SUBMITTED` → `REJECTED` | `reason` | writes `KYC_REJECTED` lifecycle event |
| `EXPIRE` | `APPROVED` → `EXPIRED` | — | re-verification required |

The reviewer recorded on `APPROVE` / `REJECT` (`reviewed_by`) is the authenticated caller, taken from the token's `sub`. A `reviewed_by` field in the body is ignored; it used to be trusted, which let any caller name any approver. A decision without an authenticated subject is refused with `401 UNAUTHENTICATED`.

### Documents
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/kyc/documents` | `{case_id, customer_id, document_type, storage_ref, mime_type?, file_size_bytes?}` | `201` `KYCDocument` (status `UPLOADED`) |
| `GET /v1/kyc/documents/{id}` | — | `200` `KYCDocument` · `404` |
| `PATCH /v1/kyc/documents/{id}` | `{action, reason?}` action ∈ `VERIFY`,`REJECT` | `200` · `422` |
| `GET /v1/kyc/cases/{case_id}/documents` | — | `200` `{items:[KYCDocument]}` |

`document_type` ∈ `PASSPORT`, `NATIONAL_ID`, `DRIVING_LICENCE`, `UTILITY_BILL`,
`BANK_STATEMENT`, `COMPANY_REGISTRATION`, `PROOF_OF_ADDRESS`, `SELFIE`. The API
stores only an opaque `storage_ref` (S3/GCS key) — never upload bytes through it.

### Lifecycle
| Method & Path | Body | Success |
|---|---|---|
| `GET /v1/kyc/customers/{customer_id}/lifecycle` | `?limit&offset` | `200` `{items:[LifecycleEvent]}` (most recent first) |

The lifecycle log is append-only; there is no write endpoint — events are produced
as a side effect of case transitions.

---

## 6. Error envelope

```json
{ "error": "BUSINESS_ERROR", "message": "invalid KYC state transition" }
```

| HTTP | `error` | Meaning |
|---|---|---|
| `400` | `INVALID_JSON` / `INVALID_ACTION` | Malformed body or unknown `action`. |
| `401` | `UNAUTHORIZED` | Missing/invalid Bearer token. |
| `401` | `MISSING_TENANT` | Token carried no tenant claim. |
| `403` | `UNAUTHORIZED` | Token lacks a KYC scope / admin role. |
| `404` | `NOT_FOUND` | No such case/document for this tenant. |
| `422` | `BUSINESS_ERROR` | Illegal lifecycle transition or invalid document type. |
| `500` | `INTERNAL_ERROR` | Unexpected fault. |

---

## 7. Quick verification

```bash
# from services/custmr-lfc-kyc, with identity-tenancy + this service running:
bash ./scripts/smoke_test.sh    # expect: ✔ All N endpoint checks passed.
```

See [`seed/SEED.md`](seed/SEED.md) for fixed IDs and copy-paste curl examples.
