# tax-jurisdiction — Frontend API Integration Guide

The jurisdiction-aware Tax Engine for ZoikoNex (ZN-ADR Domain 10). Billing and
rating never hardcode tax — they **ask this service**, which resolves the active
jurisdiction policy, applies any exemption, computes the tax with exact integer
math, and records an immutable decision returned by `tax_decision_id`. For seeded
data and bodies see [`seed/SEED.md`](seed/SEED.md).

Invariants:
- **Auth via identity-tenancy.** Bearer JWT; tenant/brand from the token, never a
  header. `/health` is public.
- **Tax decisions are Class A.** Append-only — a correction is a new decision,
  never an edit.
- **Exact money (ZN-ADR-011).** Amounts are integer minor units; rates are basis
  points. Tax = taxable × Σ(component bps) / 10000, rounded HALF_UP.
- **State machines.** Policies (`DRAFT → ACTIVE → SUPERSEDED`) and exemptions
  (`ACTIVE → REVOKED / EXPIRED`); illegal transitions return 409.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8089` |
| Token issuer | identity-tenancy `http://localhost:8080` |

## 2. Configuration

Backend environment variables (see `.env.example`). None of these are read by
the frontend directly, but they determine the behavior integrators observe
(auth failures, missing tax decisions, etc.).

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `GRPC_ADDR` | No | `:50065` | Internal gRPC listen address |
| `HTTP_ADDR` | No | `:8089` | REST gateway listen address (this is what the frontend calls) |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list |
| `POSTGRES_DSN` | **Yes** | — | Postgres connection string; service fails closed at boot if unset |
| `ALLOW_INSECURE_DB` | No | `false` | Set `true` only for local dev to allow `sslmode=disable` |
| `IDENTITY_JWKS_URL` | Yes (or `ALLOW_DEV_JWT`) | `""` | JWKS endpoint of identity-tenancy used to verify inbound JWTs |
| `ALLOW_DEV_JWT` | No | `false` | Dev-only bypass that self-mints/self-trusts JWTs when `IDENTITY_JWKS_URL` is empty — never set in shared/prod environments |
| `JWT_EXPECTED_ISSUER` | No | `""` | Optional strict `iss` claim check; empty = not validated |
| `JWT_EXPECTED_AUDIENCE` | No | `""` | Optional strict `aud` claim check; empty = not validated |
| `REDIS_ADDR` | No | `localhost:6379` | Redis host:port |
| `REDIS_PASSWORD` | No | `""` | Redis auth password |
| `KAFKA_BROKERS` | No | `""` | Comma-separated Kafka brokers the outbox relay publishes `tax.decision.recorded.v1` etc. to |
| `OUTBOX_POLL_INTERVAL` | No | `5s` | Outbox relay poll interval |
| `OUTBOX_BATCH_SIZE` | No | `100` | Max outbox rows relayed per poll |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No | `""` | OTLP HTTP trace exporter endpoint; empty falls back to stdout exporter |

## 3. Auth — federated

Verifies RS256 JWTs against identity-tenancy's JWKS (`IDENTITY_JWKS_URL` on the
backend). Mint a dev token:

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → Bearer against :8089
```
Tenant is bound to the token. **No `X-Tenant-Id` header.**

## 4. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```

| HTTP | Code | Meaning |
|---|---|---|
| 400 | `INVALID_INPUT` | Bad/missing field, malformed JSON |
| 401 | `UNAUTHORIZED` | Token missing, expired or invalid |
| 404 | `NOT_FOUND` | Policy / decision / exemption not found |
| 409 | `STATE_CONFLICT` | Illegal lifecycle transition |
| 409 | `CONCURRENCY_CONFLICT` | Optimistic lock mismatch (retryable) |
| 422 | `UNPROCESSABLE` | Currency mismatch, or tax_category not mapped |
| 500 | `INTERNAL_ERROR` | Transient (`retryable: true`) |

## 5. The determination flow

```
Billing/Rating  ──POST /v1/tax-decisions──▶  Tax Engine
                                               │
                                resolve ACTIVE jurisdiction policy
                                               │
                                check customer exemption ─► zero-rate if valid
                                               │
                                compute tax from policy rate table
                                  (external provider not integrated ⇒ 501 PROVIDER_NOT_INTEGRATED)
                                               │
                                record immutable decision + emit
                                  tax.decision.recorded.v1 (outbox)
                                               │
                          ◀──── 201 { tax_decision_id, tax_amount_minor_units, … }
```

## 6. Endpoints

### 5.1 Jurisdiction Policies

#### `POST /v1/jurisdiction-policies`
Author a new policy (starts in `DRAFT`).
```json
{
  "jurisdiction_code": "US-CA",
  "country_code": "US",
  "provider_name": "LOCAL_TABLE",
  "policy_version": "2026.06-CA-v1",
  "currency_code": "USD",
  "tax_category_map": {
    "TELECOM_USAGE": { "components": [
      { "name": "FEDERAL_EXCISE",   "rate_bps": 300 },
      { "name": "CA_STATE_TELECOM", "rate_bps": 725 }
    ]},
    "DEFAULT": { "components": [{ "name": "CA_GENERAL", "rate_bps": 500 }] }
  }
}
```
`provider_name`: `SURETAX` · `CERETAX` (external) · `LOCAL_TABLE` · `MANUAL` · `INTERNAL`.
Rates are **basis points** (725 = 7.25%). `DEFAULT` applies when a requested
category is not explicitly mapped. Returns **201**.

#### `GET /v1/jurisdiction-policies`
List. Query: `jurisdiction_code`, `status`, `page_size`, `cursor`.

#### `GET /v1/jurisdiction-policies/active?jurisdiction_code=US-CA`
Resolve the single ACTIVE policy for a jurisdiction. **404** if none.

#### `GET /v1/jurisdiction-policies/{id}` · `PUT /v1/jurisdiction-policies/{id}`
Get one; update is allowed only while `DRAFT` (else 409).

#### `POST /v1/jurisdiction-policies/{id}/activate`
`DRAFT → ACTIVE`. Automatically supersedes the prior ACTIVE policy for the same
jurisdiction (single source of truth). Returns the activated policy.

#### `POST /v1/jurisdiction-policies/{id}/supersede`
`ACTIVE → SUPERSEDED`.

---

### 5.2 Tax Decisions (the engine)

#### `POST /v1/tax-decisions` — determine tax
```json
{
  "aggregate_type": "Invoice",
  "aggregate_id": "a9900001-0000-4000-8000-000000000001",
  "jurisdiction_code": "US-CA",
  "tax_category": "TELECOM_USAGE",
  "usage_type": "DATA",
  "taxable_amount_minor_units": 10000,
  "currency_code": "USD",
  "customer_id": "optional — enables exemption lookup"
}
```
Returns **201** with the recorded decision:
```json
{
  "tax_decision_id": "…",
  "taxable_amount_minor_units": 10000,
  "tax_amount_minor_units": 1025,
  "currency_code": "USD",
  "tax_breakdown": [
    { "name": "FEDERAL_EXCISE",   "rate_bps": 300, "amount_minor_units": 300 },
    { "name": "CA_STATE_TELECOM", "rate_bps": 725, "amount_minor_units": 725 }
  ],
  "is_fallback": false,
  "provider_name": "LOCAL_TABLE",
  "policy_version_id": "2026.06-CA-v1"
}
```
- **404** if no ACTIVE policy for the jurisdiction.
- **422** if `currency_code` ≠ the policy currency, or `tax_category` is not
  mapped (and no `DEFAULT`).
- If `customer_id` has a valid exemption, the decision is zero-rated and carries
  `exemption_id`.
- If the policy's provider is external (SureTax/CereTax), the request is refused
  with `501 PROVIDER_NOT_INTEGRATED`: those providers are not called yet, and a
  cached table is not presented as their answer (backend #112). Local decisions
  carry no `provider_request_id` or provider response.

#### `POST /v1/service-tax-decisions` — determine tax for a named tenant (service only)
Same body and answer as `POST /v1/tax-decisions`. For work with no signed-in
user, such as billing's monthly bill run: the caller must be a machine identity
of the platform tenant holding exactly the scope `platform:tax:decide`, and names
the tenant in `X-Tenant-ID`. No person and no admin role is accepted.

#### `GET /v1/tax-decisions`
List by `jurisdiction_code` (+`page_size`/`cursor`), **or** all decisions for one
source via `?aggregate_type=Invoice&aggregate_id=…`.

#### `GET /v1/tax-decisions/dashboard`
`{ "decisions_by_jurisdiction": { "US-CA": 12 }, "fallback_decision_count": 1 }`.

#### `GET /v1/tax-decisions/{id}`
Get one decision. **404** if not found.

---

### 5.3 Tax Exemptions

#### `POST /v1/tax-exemptions`
```json
{
  "customer_id": "c0570001-0000-4000-8000-000000000001",
  "jurisdiction_code": "US-CA",
  "tax_category": "TELECOM_USAGE",
  "certificate_ref": "CA-EXEMPT-2026-0001",
  "exemption_reason": "Government entity",
  "valid_to": "2027-01-01T00:00:00Z"
}
```
`tax_category` omitted = applies to all categories. `valid_to` omitted = no
expiry. Returns **201** (`ACTIVE`).

#### `GET /v1/tax-exemptions`
List. Query: `customer_id`, `status`, `page_size`, `cursor`.

#### `GET /v1/tax-exemptions/{id}` · `POST /v1/tax-exemptions/{id}/revoke`
Get one; revoke moves `ACTIVE → REVOKED`.

---

## 7. Gotchas

1. **No `X-Tenant-Id` header** — tenant is bound to the JWT.
2. **Need identity-tenancy running** for any authenticated call.
3. **A jurisdiction must have an ACTIVE policy** before tax can be determined for
   it — otherwise 404. Create → activate first.
4. **Rates are basis points, amounts are minor units** — never floats.
5. **Decisions are immutable** — re-determining creates a new decision; correct
   by issuing a new one, never by editing.
6. **`is_fallback: true`** appears only on decisions recorded before 2026-12-23,
   when a cached table stood in for an external provider; surface them for
   revenue assurance review. New decisions are never fallbacks.

## 8. Smoke-test

```bash
cd services/tax-jurisdiction
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```

## Actor fields

`created_by`, `updated_by` are recorded from the authenticated caller (the token's `sub`). The same fields in a request body are ignored, and a token without a subject is refused with `401`.
