# revenue-assurance — Frontend API Integration Guide

Detects revenue leakage across the money trace (usage→rating→billing→payment→
settlement) via reconciliation runs, leakage cases and assurance rules (ZN-ADR
Domain 14). For seeded data and bodies see [`seed/SEED.md`](seed/SEED.md).

Scope (P1-9): Revenue Assurance detects **leakage**; Fraud detects **abuse** —
separate engines. This service is **read-only** against other domains and owns
only its own reconciliation results, leakage cases and rules.

Invariants:
- **Auth via identity-tenancy.** Bearer JWT; tenant/brand from the token, never a
  header. `/health` is public.
- **Exact money (ZN-ADR-011).** `leakage_amount_minor_units` integer minor units +
  ISO 4217 currency.
- **State machines.** Runs, cases and rules each have a lifecycle; illegal
  transitions return 409/422.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8087` |
| Token issuer | identity-tenancy `http://localhost:8080` |

## 2. Configuration

Backend reads these environment variables (see `.env.example`). Never commit
real values — `POSTGRES_DSN` in particular carries a live credential in `.env`.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `POSTGRES_DSN` | Yes (no default) | — | Postgres connection string. Boot fails closed (`Validate()`) if unset or insecure, per CLAUDE.md §15. |
| `ALLOW_INSECURE_DB` | No | `false` | Set `true` only in local/dev to permit `sslmode=disable` on `POSTGRES_DSN`. Must stay `false` in staging/production. |
| `GRPC_ADDR` | No | `:50062` | Internal gRPC listen address. |
| `HTTP_ADDR` | No | `:8087` | HTTP REST gateway listen address. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `IDENTITY_JWKS_URL` | No (but required for real auth) | empty | JWKS endpoint of identity-tenancy used to verify RS256 JWTs. Empty forces the dev fallback path (see `ALLOW_DEV_JWT`). |
| `ORDERING_URL`, `INTEGRATION_URL` | For the carrier to billing check | empty (route answers `503 NOT_CONFIGURED`) | order-management-provisioning and integration-ecosystem base URLs, read with the caller's own token. |
| `JWT_EXPECTED_ISSUER` | No | empty | Optional `iss` claim check. Empty = skip. |
| `JWT_EXPECTED_AUDIENCE` | No | empty | Optional `aud` claim check. Empty = skip. |
| `ALLOW_DEV_JWT` | No | `false` | Must be `true` to allow the self-minted/self-trusted dev JWT fallback when `IDENTITY_JWKS_URL` is empty. Never set in staging/production — this is an auth-bypass path. |
| `REDIS_ADDR` | No | `localhost:6379` | Redis address for verifier/JWKS-adjacent caching. |
| `REDIS_PASSWORD` | No | empty | Redis auth password. |
| `KAFKA_BROKERS` | No | empty (Kafka disabled) | Comma-separated Kafka broker list for the transactional outbox poller (CLAUDE.md P0-4). |

## 3. Auth — federated

Verifies RS256 JWTs against identity-tenancy's JWKS (`IDENTITY_JWKS_URL` on the
backend). Mint a dev token:

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → Bearer against :8087
```

### Headers

| Header | When to send | Format |
|---|---|---|
| `Authorization: Bearer <access_token>` | Every route except `GET /health` | RS256 JWT minted/verified via identity-tenancy's JWKS |
| `X-Correlation-Id` | Optional | UUID; echoed back on the response and in the error envelope; auto-generated if omitted |

There is **no `X-Tenant-Id` / `X-Brand-Id` header** on this service — unlike
identity-tenancy, tenant and brand are bound from the verified JWT claims
(`tenant_id`, `brand_id`) by `AuthMiddleware`, never read from a request header.
Sending one has no effect; requests missing tenant context on the token are
rejected `400 MISSING_TENANT_ID` by `RequireTenantID`.

Every protected route additionally requires a scope match via `RequireScope("revenue")`:
the JWT's `roles` claim must contain `role_tenant_admin`, `role_platform_admin`,
`Platform Owner`, `Tenant Admin`, or any role containing the substring `revenue`
(case-insensitive). Missing scope → `403 UNAUTHORIZED`.

## 4. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```

| HTTP | Meaning |
|---|---|
| 400 | Bad/missing field, malformed JSON |
| 401 | Token missing/expired/invalid |
| 404 | Resource doesn't exist |
| 409 / 422 | Illegal lifecycle transition |
| 500 | Transient (`retryable:true`) |

## 5. Lifecycles (why you get 409/422)

- **Reconciliation run:** `RUNNING → COMPLETED / FAILED / PARTIAL`.
- **Leakage case:** `OPEN → UNDER_INVESTIGATION → RESOLVED / WRITTEN_OFF /
  FALSE_POSITIVE`.
- **Assurance rule:** `DRAFT → ACTIVE → DISABLED → ARCHIVED`.

## 6. Endpoint matrix

All 25 routes registered in `internal/delivery/http/server.go`. Every route below
except `GET /health` requires `Bearer` + the `revenue` scope (see §3). Tenant/brand
are bound from the JWT, never a header/body field. `{id}` path params are the
resource UUID.

### Reconciliation runs

| Method & Path | Bearer? | Body | Success |
|---|:---:|---|---|
| `POST /v1/reconciliation-runs` | Yes | `{run_type, period_start, period_end}` | 201 run object |
| `GET /v1/reconciliation-runs` | Yes | query: `status?, run_type?, cursor?, page_size?` | 200 `{data:[…runs], next_cursor}` |
| `GET /v1/reconciliation-runs/dashboard` | Yes | – | 200 `{status_counts:{…}}` |
| `POST /v1/reconciliation-runs/carrier-to-billing` | Yes | – | 200 `{run_id, status, lines, checked, matched, mismatched, not_checked, leakage_case_ids}` (see "Carrier to billing check") |
| `GET /v1/reconciliation-runs/{id}` | Yes | – | 200 run object |
| `POST /v1/reconciliation-runs/{id}/complete` | Yes | `{records_checked, records_matched, records_mismatched, records_missing, leakage_cases_opened, summary_notes, evidence_id}` (service account only; evidence_id required; counts must not be negative) | 200 `{status:"COMPLETED"}` |
| `POST /v1/reconciliation-runs/{id}/fail` | Yes | `{error_details}` | 200 `{status:"FAILED"}` |
| `POST /v1/reconciliation-runs/{id}/partial` | Yes | `{records_checked, records_matched, records_mismatched, records_missing, leakage_cases_opened, summary_notes, error_details, evidence_id}` (service account only; evidence_id required; counts must not be negative) | 200 `{status:"PARTIAL"}` |
| `GET /v1/reconciliation-runs/{id}/leakage-cases` | Yes | query: `page_size?` | 200 `{data:[…cases]}` |

### Leakage cases

| Method & Path | Bearer? | Body | Success |
|---|:---:|---|---|
| `POST /v1/leakage-cases` | Yes | `{run_id, leakage_type, severity, description, leakage_amount_minor_units?, currency_code, source_aggregate_type, source_aggregate_id}` | 201 case object |
| `GET /v1/leakage-cases` | Yes | query: `status?, leakage_type?, severity?, cursor?, page_size?` | 200 `{data:[…cases], next_cursor}` |
| `GET /v1/leakage-cases/dashboard` | Yes | – | 200 dashboard object |
| `GET /v1/leakage-cases/{id}` | Yes | – | 200 case object |
| `POST /v1/leakage-cases/{id}/investigate` | Yes | `{assigned_to}` | 200 `{status:"UNDER_INVESTIGATION"}` |
| `POST /v1/leakage-cases/{id}/resolve` | Yes | `{resolution_notes}` | 200 `{status:"RESOLVED"}` |
| `POST /v1/leakage-cases/{id}/write-off` | Yes | `{reason}` | 200 `{status:"WRITTEN_OFF"}` |
| `POST /v1/leakage-cases/{id}/false-positive` | Yes | `{reason}` | 200 `{status:"FALSE_POSITIVE"}` |

### Assurance rules

| Method & Path | Bearer? | Body | Success |
|---|:---:|---|---|
| `POST /v1/assurance-rules` | Yes | `{name, description, rule_type, config_json, applicable_run_type}` | 201 rule object |
| `GET /v1/assurance-rules` | Yes | query: `cursor?, page_size?` | 200 `{data:[…rules], next_cursor}` |
| `GET /v1/assurance-rules/active` | Yes | – | 200 `{data:[…rules]}` |
| `GET /v1/assurance-rules/{id}` | Yes | – | 200 rule object |
| `PUT /v1/assurance-rules/{id}` | Yes | `{name, description, config_json, applicable_run_type}` | 200 `{status:"updated"}` |
| `POST /v1/assurance-rules/{id}/activate` | Yes | — | 200 `{status:"ACTIVE"}` |
| `POST /v1/assurance-rules/{id}/disable` | Yes | — | 200 `{status:"DISABLED"}` |
| `POST /v1/assurance-rules/{id}/archive` | Yes | — | 200 `{status:"ARCHIVED"}` |

### Health

| Method & Path | Bearer? | Body | Success |
|---|:---:|---|---|
| `GET /health` | – | – | 200 |

Full field-level request/response payload examples (with seeded IDs) are in
[`seed/SEED.md`](seed/SEED.md) §4 — this table is the standalone source of truth
for which routes exist, their auth, and their shapes.

## 7. Gotchas

1. **No `X-Tenant-Id` header** — tenant is bound to the JWT.
2. **Need identity-tenancy running** for any call — its JWKS verifies your token.
3. **Money is integer minor units** on leakage amounts.
4. **Lifecycle actions are state-sensitive** — e.g. you can only `complete` a
   `RUNNING` run; otherwise 409/422.
5. **This is a detection/reporting plane** — it never mutates other domains'
   data; it reads and records its own findings.

## 8. Smoke-test

```bash
cd services/revenue-assurance
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```

## Actor fields

`created_by`, `updated_by` are recorded from the authenticated caller (the token's `sub`). The same fields in a request body are ignored, and a token without a subject is refused with `401`.

## Carrier to billing check (MVNO-C business flows section 6)

`POST /v1/reconciliation-runs/carrier-to-billing` (no body) checks every line
ZoikoNex bills (ACTIVE order activations, `GET /v1/order-activations/active` on
order-management) against what the carrier reports for it (canonical
`POST /v1/providers/provisioning/subscribers/lookup` on integration-ecosystem),
with the **caller's own token**: the caller also needs scope `order` and
`integration:provider:invoke` (a tenant admin has both).

| Carrier says | Result |
|---|---|
| ACTIVE, same plan (or plan not mapped) | matched |
| ACTIVE, another plan | leakage case `CARRIER_PLAN_MISMATCH` (MEDIUM) |
| SUSPENDED or DEACTIVATED | leakage case `BILLED_LINE_NOT_LIVE` (HIGH) |
| PENDING, UNKNOWN, or the carrier cannot be asked | not checked |

The run is recorded as `CARRIER_TO_BILLING`: `COMPLETED` when every line was
checked, `PARTIAL` otherwise (the reasons are in the run's error details), and
`FAILED` when the billed lines cannot be read. Answer `200 {run_id, status,
lines, checked, matched, mismatched, not_checked, leakage_case_ids}`.

**Check only**: carrier data is never charged from (decision 2026-12-19), and a
case carries no amount. Lines still in BeQuick are not ZoikoNex activations, so
they are not checked; an "unbilled line" check waits for those lines to be
brought over (#193). Each run opens its own cases, so a difference found twice
appears in both runs.

