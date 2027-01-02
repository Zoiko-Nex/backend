# usage-ingestion-mediation — Frontend API Integration Guide

Everything the frontend needs to integrate with the usage-ingestion-mediation
service (ZoikoNex **Domain 6 — Usage Ingestion, Mediation & Rating**).

This service ingests raw usage events (CDRs, roaming, IoT, eSIM, commercial
charges), **mediates** them (dedup → validate → normalise), parks anything it
cannot resolve in a **suspense** queue, and **rates** normalised records into
billable charges. Platform invariants the frontend must respect:

- **ZN-ADR-011 — Exact money.** All amounts are **integer minor units + currency
  code**, never floats. `1048576000` + `USD` = `$10,485,760.00`.
- **ZN-ADR auth — Tenant from the token.** `tenant_id`/`brand_id` come from the
  JWT, never from a header or body. (The previous `X-Tenant-ID` header-trust path
  was removed — it was a tenant-isolation hole.)
- **Append-only mediation.** Raw and normalised records move through a state
  machine (`RECEIVED → NORMALISED | SUSPENDED | DUPLICATE`, then `→ RATED`); they
  are never edited or deleted. Re-rating a record returns `422 ALREADY_RATED`.
  Suspended records are worked through review → recycle | write-off (§8).

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8094` |
| Token issuer (identity-tenancy) | `http://localhost:8080` |
| Protocol | JSON over HTTP/1.1 |

> The frontend talks **only** to the REST gateway on `:8094` (the `HTTP_ADDR`
> default in `config.go`, `.env.example` and `docker-compose.yml`).

---

## 2. Configuration (backend env vars)

Set via `.env` (see `.env.example` in this service directory — never commit
real values). The config loader (`internal/config/config.go`) fails closed at
boot if `POSTGRES_DSN`/`DATABASE_URL` is missing or unencrypted without
`ALLOW_INSECURE_DB=true` (CLAUDE.md §15).

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `POSTGRES_DSN` | Yes* | — | Connection string for this domain's owned schema. Boot fails if unset. |
| `DATABASE_URL` | No | — | Back-compat alias for `POSTGRES_DSN` (docker-compose). `POSTGRES_DSN` wins. |
| `ALLOW_INSECURE_DB` | No | `false` | Permits `sslmode=disable`. Local dev only — never `true` in staging/prod. |
| `HTTP_ADDR` | No | `:8094` | REST gateway bind address. |
| `GRPC_ADDR` | No | `:50064` | Internal gRPC bind address (mTLS between services). |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `IDENTITY_JWKS_URL` | No | `""` | identity-tenancy JWKS endpoint used to verify RS256 JWTs by `kid`. Empty = dev fallback (requires `ALLOW_DEV_JWT=true`). |
| `INTEGRATION_URL` | No | `""` | integration-ecosystem base URL, for carrier usage (§8b). Empty = carrier usage routes answer `503 NOT_CONFIGURED`. |
| `JWT_EXPECTED_ISSUER` | No | `""` | Optional `iss` claim check; empty = skip. |
| `JWT_EXPECTED_AUDIENCE` | No | `""` | Optional `aud` claim check; empty = skip. |
| `ALLOW_DEV_JWT` | No | `false` | Must be `true` to allow a self-minted/self-trusted local JWT key when `IDENTITY_JWKS_URL` is empty (auth-bypass guard). Local dev only. |
| `KAFKA_BROKERS` | No | `""` (disabled) | Comma-separated broker list for the outbox relay (P0-4 transactional outbox). |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No | `""` | OTLP HTTP trace endpoint. Empty = dev stdout exporter. |

---

## 3. Auth — federated, no login endpoint here

usage-ingestion-mediation does **not** authenticate users. It **verifies** RS256
JWTs issued by identity-tenancy against that service's JWKS
(`IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`, configured on the
backend). Flow:

```
  identity-tenancy: POST /v1/sessions (email+pwd)  → access_token
                    POST /oauth/v1/token (machine)  → access_token
                         │  Authorization: Bearer <access_token>
                         ▼
  usage-ingestion-mediation: tenant/brand read from token claims
```

| Header | When | Format |
|---|---|---|
| `Authorization: Bearer <token>` | Every route except `/health`, `/healthz` | JWT from identity-tenancy |
| `X-Correlation-ID: <uuid>` | Optional | Echoed back; auto-generated if omitted. **Log it.** |
| `Idempotency-Key: <key>` | Optional on writes | Replays return `409 IDEMPOTENCY_KEY_USED` |

Missing/invalid token → `401 UNAUTHORIZED`. If the token carries no tenant claim
the request is rejected `400 MISSING_TENANT_ID`. Tenant prefixes (`ten_`,
`brnd_`) are normalised server-side to bare UUIDs.

---

**Customers' records (closure item 12).** Reading normalised and rated usage, suspense and carrier usage also needs the permission `customer:record:back-office`; tenant admins have it, and a service's own token passes. Everyone else gets 403 `IDENTITY_CHECK_NEEDED`: support staff check the customer's identity and use the customer page (customer-account). Every view by a person is logged as `customer.records.viewed`.

## 4. Error envelope

Every error shares one shape:

```json
{ "code": "ALREADY_RATED", "message": "...", "details": {},
  "correlation_id": "…", "retryable": false }
```

| HTTP | `code` | Meaning |
|---|---|---|
| 400 | `INVALID_INPUT` | Malformed body / missing or invalid `source_type` |
| 400 | `MISSING_TENANT_ID` | Token carried no tenant claim |
| 401 | `UNAUTHORIZED` | Missing/invalid Bearer token |
| 404 | `NOT_FOUND` | Normalised / rated / suspense record not found |
| 409 | `IDEMPOTENCY_KEY_USED` | Replay of a used `Idempotency-Key` |
| 422 | `ALREADY_RATED` | Normalised record already rated |
| 422 | `INVALID_STATUS` | Record is not in a rateable state |
| 422 | `INVALID_TRANSITION` | Suspense state machine rejected the action |
| 500 | `INTERNAL_ERROR` | Server fault (`retryable: true`) |

---

## 5. Ingestion

`POST /v1/usage/ingest` accepts a single raw usage event. The mediation pipeline
runs synchronously and the response tells you the outcome.

| Method | Path | Purpose |
|---|---|---|
| POST | `/v1/usage/ingest` | Ingest + mediate one raw usage record |

**Ingest**
```http
POST /v1/usage/ingest
Authorization: Bearer <token>

{ "source_type": "CDR_DATA", "source_system": "MNO-FEED-1",
  "external_record_id": "EXT-DATA-001",
  "msisdn": "+14155550100",
  "subscriber_id": "…", "account_id": "…", "customer_id": "…",
  "usage_start_at": "2026-06-17T10:00:00Z",
  "usage_end_at": "2026-06-17T10:05:00Z",
  "quantity": 104857600, "quantity_unit": "BYTES",
  "raw_payload": { "bytes": 104857600, "apn": "internet" } }
→ 201 { "raw_record_id": "…", "status": "NORMALISED", "normalised_id": "…" }
```

`source_type ∈ {CDR_VOICE, CDR_DATA, CDR_SMS, CDR_MMS, ROAMING, ILD, IOT,
NETWORK_API, ESIM, COMMERCIAL, ACTIVATION_FEE, DEVICE_PROTECTION}`. An unknown
value → `400 INVALID_INPUT`.

Outcomes (response `status`, and the HTTP code returned):

| `status` | HTTP | Meaning |
|---|---|---|
| `NORMALISED` | 201 | Validated and normalised; ready for rating (`normalised_id` returned) |
| `SUSPENDED` | 201 | Could not be resolved; parked in suspense (`suspense_id` + `failure_reason` returned) |
| `DUPLICATE` | 200 | `external_record_id` already seen for this tenant — ignored |

Mediation suspends a record when subscriber context is missing — at least one of
`subscriber_id`/`msisdn`/`imsi`/`iccid`, **and** `account_id`, **and**
`customer_id` are required, plus a resolvable `usage_type`.

---

## 6. Normalised records

| Method | Path | Purpose |
|---|---|---|
| GET | `/v1/usage/normalised` | List normalised usage records for the caller's tenant |

`GET /v1/usage/normalised` requires the standard `Authorization: Bearer <token>`
header (tenant/brand read from the JWT, same as every other route). Query
params: `status`, `usage_type` (both optional filters), `limit` (default `20`),
`offset` (default `0`).

```http
GET /v1/usage/normalised?status=NORMALISED&usage_type=DATA&limit=20&offset=0
Authorization: Bearer <token>

→ 200 {
  "data": [{
    "subscriber_id": "…", "usage_type": "DATA",
    "quantity": 104857600, "unit": "BYTES",
    "start_at": "2026-06-17T10:00:00Z", "end_at": "2026-06-17T10:05:00Z",
    "status": "NORMALISED",
    "rated_amount_minor_units": null, "rated_currency_code": null,
    "roaming_partner": null
  }],
  "pagination": { "offset": 0, "limit": 20, "total": 1, "has_more": false },
  "meta": { "request_id": "…", "service_version": "…", "record_count": 1 }
}
```

The response DTO is a deliberately lean 8-field-per-record projection (not the
full raw model); `rated_amount_minor_units`/`rated_currency_code` are omitted
(`null`/absent) until the record is rated, and `roaming_partner` is only
present for roaming usage.

---

## 7. Rating

Turn a `NORMALISED` record into a rated charge. Money math is performed
server-side in minor units: `charge_amount = round(quantity × rate_per_unit)` and
`tax_amount = round(charge_amount × tax_rate_bps / 10000)`.

| Method | Path | Purpose |
|---|---|---|
| POST | `/v1/usage/normalised/{id}/rate` | Rate a normalised record |
| GET | `/v1/usage/rated` | List rated records (filters: `usage_type`, `is_billable`, `limit`, `offset`) |
| GET | `/v1/usage/rated/{id}` | Fetch one rated record |

**Rate a normalised record**
```http
POST /v1/usage/normalised/{id}/rate
{ "product_id": "…", "catalog_version_id": "v2.1", "charge_code": "DATA-BASIC",
  "rate_per_unit": 10, "currency_code": "USD",
  "tax_category": "TELECOM_DATA", "tax_rate_bps": 800,
  "is_billable": true,
  "partner_cost_minor_units": 5, "partner_currency_code": "USD",
  "evidence_id": "ev-usage-001" }
→ 201 {
  "id": "…", "normalised_id": "…", "is_billable": true,
  "rate_per_unit": 10, "quantity_rated": 104857600,
  "charge_amount_minor_units": 1048576000, "currency_code": "USD",
  "tax_rate_bps": 800, "tax_amount_minor_units": 83886080,
  "usage_type": "DATA", "rated_at": "…" }
```

`currency_code` is required (omitting it → `500 INTERNAL_ERROR`). Non-billable
records (e.g. bundle allowance consumed) pass `"is_billable": false` with a
`non_billable_reason` and optional `allowance_id` / `allowance_consumed` /
`allowance_unit`. Re-rating an already-rated record → `422 ALREADY_RATED`; a
record not in a pending/late state → `422 INVALID_STATUS`.

`GET /v1/usage/rated` returns `{ "rated_records": [...], "count": N }`.

---

## 8. Suspense queue

Records the pipeline could not resolve, parked for operator investigation.

| Method | Path | Purpose |
|---|---|---|
| GET | `/v1/usage/suspense` | List entries (filters: `status`, `limit`, `offset`) |
| GET | `/v1/usage/suspense/{id}` | Fetch one entry |
| POST | `/v1/usage/suspense/{id}/review` | Assign to an operator. Body `{"assigned_to"}` → `UNDER_REVIEW` |
| POST | `/v1/usage/suspense/{id}/write-off` | Close as unrecoverable. Body `{"notes"}` (required) → `WRITTEN_OFF` |
| POST | `/v1/usage/suspense/{id}/recycle` | Re-run mediation after a correction (below) |

### Recycle

```json
POST /v1/usage/suspense/{id}/recycle
{
  "corrected_by": "ops.user@tenant",          // required
  "notes": "account resolved from MNO roster", // required
  "subscriber_id": "uuid",                     // optional corrections
  "account_id": "uuid",
  "customer_id": "uuid"
}
```

- The raw record is never changed. Quantity, unit, product, catalogue version
  and charging model come from what was stored at ingest. Corrected ids go on
  the new normalised record, and the change is written into the suspense
  `resolution_notes` with `corrected_by`.
- `200` → `{raw_record_id, status: "RECYCLED", normalised_id, suspense_id}`; a
  `UsageNormalised` outbox event is written, the same as a fresh ingest.
- `422 STILL_INVALID`: it would fail mediation again; the entry stays open.
- `409 RECYCLE_INPUTS_MISSING`: the record was ingested before quantity was
  stored (migration `000005`). Write it off and re-ingest from source.
- `409 STATE_CONFLICT`: entry already recycled or written off.

`GET /v1/usage/suspense` returns `{ "suspense_entries": [...], "count": N }`.

---

## 8b. Carrier usage (MVNO-C business flows, section 6)

A line's allowances as the carrier reports them: what each bucket holds, what is
used and what remains. Read through integration-ecosystem's canonical
`POST /v1/providers/provisioning/subscribers/usage`, **with the caller's own token**
(so the caller also needs `integration:provider:invoke`; a tenant admin has it).

| Method | Path | Notes |
|---|---|---|
| POST | `/v1/usage/carrier-usage/refresh` | Body `{"msisdn","iccid"}` (both needed by Nexus). Reads the carrier now and records a snapshot. `201` snapshot / `400` / `502 CARRIER_UNAVAILABLE` (nothing recorded). `usage:write` |
| GET | `/v1/usage/carrier-usage?msisdn=` | The line's latest snapshot. `200` / `404` when never read. `usage:read` |

Snapshot: `{snapshot_id, msisdn, iccid_last4, provider, provider_invocation_id, read_at, buckets[{category, scope, limit, used, remaining: {amount, unit}, blocked, auto_renew, expires_at?, provider_reference}], created_at, created_by}`.

- Amounts are exact decimal strings in the carrier's unit (`"511.857"` `MB`, `"6"` `GB`):
  convert for display, never for billing, without an agreed base.
- `scope`: `HOME`, `HOME_AND_DOMESTIC_ROAMING`, `INTERNATIONAL_ROAMING`, or `UNMAPPED`.
- Snapshots are appended and never changed (`usage.carrier_usage_snapshots`).
- Not rated or billed: reconciling to subscriptions and retail rating is a separate,
  undecided step.

### Usage by month (issue #114)

`GET /v1/usage/figures?brand_id=&from=YYYY-MM&to=YYYY-MM` (up to 24 months, `usage:read`):
`200 {months[{month, category: DATA|VOICE|SMS, unit: MB|MINUTE|MESSAGE, amount, lines, internal}]}`.
Totals only, no line's own usage.

ordering reads each active line once a day at the carrier, just after midnight UTC, and
publishes `ordering.line.usage_read.v1` (consumer group `usage-ingestion-line-usage`). The
carrier gives a running count per allowance, so the use of a day is the difference between
two readings. It is for reports and checks only: nothing is charged from it.

- **How exact it is:** use before a line's first reading is not counted, nor is use between
  the last reading and a renewal. The use since the last reading belongs to the day before.
- A count lower than the last one began again at zero (renewal), so all of it is new.
- A GB is 1024 MB: the carrier's own limits show it (an allowance of 6 GB has a limit of 6144).
- An unknown unit or category is left out, with the log alert `LINE_USAGE_UNIT_UNKNOWN`. A
  reading that can never be stored raises `LINE_USAGE_NOT_RECORDED`.

## 9. Events emitted (transactional outbox)

Each successful state change writes an event in the same DB transaction (P0-4),
drained by the outbox relay so downstream domains (billing-invoice, fraud-risk)
can consume them:

| `event_type` | Aggregate | Emitted when |
|---|---|---|
| `UsageNormalised` | `NormalisedRecord` | A raw record is validated and normalised |
| `UsageRated` | `RatedRecord` | A normalised record is rated (carries charge/tax minor units, currency) |
| `usage.carrier_usage.recorded.v1` | `CarrierUsageSnapshot` | A carrier usage read is recorded (last 4 digits of the number only) |

Events carry `tenant_id` / `brand_id` and `schema_version: v1`.

---

## 10. Health

| Method | Path | Purpose |
|---|---|---|
| GET | `/health` | Liveness — `{ "status": "healthy" }` (public) |
| GET | `/healthz` | Readiness — pings the DB pool (public) |

---

## 11. Quick start

```bash
# 1. start identity-tenancy (token issuer)        :8080
# 2. apply migrations / seed (if applicable)
# 3. run with federation auth
cd services/usage-ingestion-mediation
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server   # :8094
# 4. smoke test
IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
```

## Permissions

A route that needs a permission answers `403 FORBIDDEN` when the token's `roles` claim lacks it. `GET /v1/usage/*` routes need `usage:read`; ingest, rate, review, write-off and recycle need `usage:write`. A tenant admin (`role_tenant_admin`) or platform admin passes every check. A granted action pattern such as `usage:*` also passes. Matching uses identity-tenancy's rules (exact, `*`, or `prefix:*` on `:` boundaries), so a role whose name merely mentions the domain does not.

## Actor fields

`created_by`, `updated_by` and `rated_by` are recorded from the authenticated caller (the token's `sub`). The same fields in a request body are ignored, and a token without a subject is refused with `401`.
