# reporting-regulatory — Frontend API Integration Guide

Everything the frontend and integration systems need to integrate with the reporting-regulatory service.
For seeded test data, see [`seed/SEED.md`](seed/SEED.md).

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8098` |
| Protocol | JSON over HTTP/1.1 |
| gRPC `:50068` | **Internal service-to-service communication only.** |

The frontend client communicates with this service via the HTTP port `:8098`.

---

## 2. Configuration / Environment Variables

The service is configured entirely via environment variables (see `.env.example`). No value has a hardcoded secret default.

| Variable | Required | Default | Purpose |
|---|:---:|---|---|
| `POSTGRES_DSN` | Yes | *(none — fails closed at boot)* | PostgreSQL connection string. Service refuses to start if unset or if it fails the DSN security policy. |
| `ALLOW_INSECURE_DB` | No | `false` | Permits `sslmode=disable` DSNs. Local dev only; never `true` outside local environments. |
| `GRPC_ADDR` | No | `:50068` | Internal gRPC listen address (service-to-service, mTLS in production). |
| `HTTP_ADDR` | No | `:8098` | HTTP/REST gateway listen address. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated list of allowed CORS origins. |
| `IDENTITY_JWKS_URL` | No | *(empty — dev fallback)* | JWKS endpoint of `identity-tenancy` used to verify inbound JWTs. Must be set explicitly outside local dev. |
| `KAFKA_BROKERS` | No | *(empty — outbox publishing disabled)* | Comma-separated Kafka broker list for the transactional outbox relay that publishes regulatory export events. |
| `CUSTOMER_ACCOUNT_URL`, `INTEGRATION_URL`, `FRAUD_RISK_URL` | For the FCC record | *(empty — `POST /v1/fcc/sim-change-metrics` answers 503)* | Where the FCC SIM-change record's figures are read from, with the caller's token. |
| `BILLING_URL`, `ORDER_URL`, `IDENTITY_TOKEN_URL`, `REPORTING_CLIENT_ID`, `REPORTING_CLIENT_SECRET` | For the monthly email | *(empty: nothing is sent)* | A service account in the platform tenant with only the scopes `platform:billing:figures` and `platform:order:figures`. Never commit the secret. |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USE_TLS`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM_ADDRESS`, `SMTP_FROM_NAME` | For the monthly email | *(empty: nothing is sent)* | The same mail settings customer-account uses. The production Compose file must pass all of these to this service; it does not yet. |

---

## 3. Headers / Auth

Every mutation and query request must include the following headers for proper authentication, tenancy, and tracing:

| Header | Required | Format / Description |
|---|:---:|---|
| `Authorization` | Yes | `Bearer <access_token>` (RS256 JWT issued by the identity-tenancy service) |
| `X-Tenant-ID` | Yes | UUID string corresponding to the tenant partition. Enforces Row Level Security. |
| `X-Brand-ID` | Yes | UUID string representing the brand context. |
| `X-Correlation-ID`| No | UUID string to trace request propagation. Highly recommended. |
| `Idempotency-Key` | Yes (for mutations) | Unique client-provided key to prevent duplicate creation/actions. |

---

## 4. Error Handling

All errors from this service conform to the standard ZoikoNex error envelope structure:

```json
{
  "code": "ERROR_CODE_STRING",
  "message": "Descriptive, human-readable error explanation",
  "details": {},
  "correlation_id": "corr-uuid-value",
  "retryable": false
}
```

### Common Error Codes

| HTTP Status | Error Code | Description |
|---|---|---|
| 400 | `INVALID_REQUEST` | Malformed JSON body or path parameter. |
| 400 | `MISSING_FIELDS` | Required payload properties are empty. |
| 401 | `UNAUTHORIZED` | Token missing or signature verification failed. |
| 404 | `NOT_FOUND` | Specified export record does not exist. |
| 422 | `TRANSITION_FAILED` | Illegal state machine transition requested. |
| 500 | `INTERNAL_ERROR` | An unexpected server error occurred (retryable: true). |

---

## 5. Endpoint Matrix

All paths are relative to the service's base URL (`http://localhost:8098`).

| Method & Path | Auth? | Idempotency? | Description | Success |
|---|:---:|:---:|---|---|
| `POST /v1/exports` | ✅ | ✅ | Create a new regulatory export in `GENERATING` state | `201 Created` |
| `GET /v1/exports` | ✅ | – | Search and list regulatory exports (paginated, with filters) | `200 OK` |
| `GET /v1/exports/{id}` | ✅ | – | Retrieve detail of a single export by its UUID | `200 OK` |
| `POST /v1/exports/{id}/ready` | ✅ | – | Mark export as `READY` with `{storage_ref, evidence_id, policy_version_id}`. `signature` and `signing_key_id` are refused (400): exports stay unsigned until the platform signs them (#148) | `200 OK` |
| `POST /v1/exports/{id}/submit` | ✅ | – | Record a filing made outside ZoikoNex: body `{filing_reference}` (the regulator's reference, required); the filer is taken from the token. Nothing is sent to the regulator | `200 OK` |
| `POST /v1/exports/{id}/acknowledge` | ✅ | – | Transition export status to `ACKNOWLEDGED` (terminal) | `200 OK` |
| `POST /v1/exports/{id}/fail` | ✅ | – | Transition export status to `FAILED` (terminal) | `200 OK` |
| `GET /v1/exports/{id}/content` | ✅ | – | The stored content of a generated export, byte for byte; `X-Content-SHA256` carries its hash. `reporting:read` | `200` / `404` |
| `POST /v1/fcc/sim-change-metrics` | ✅ | `{from, to}` (RFC 3339) | Generate the FCC SIM-change record for the caller's tenant (see below). `reporting:write` | `201 {export, content_sha256, content}` / `502 SOURCE_UNAVAILABLE` / `503 NOT_CONFIGURED` |
| `GET /v1/monthly-mail?brand_id=` | ✅ | – | Who gets the brand's monthly figures: `{ready, settings{recipients, enabled}, mails[{month, recipient, status, attempts}]}`. `ready` is false while the settings above are missing. `reporting:read` | `200` |
| `POST /v1/monthly-mail` | ✅ | ✅ | `{brand_id, brand_name, recipients[] (up to 10), enabled}`; replaces what was there. `reporting:write` | `200`, as above / `400 INVALID_INPUT` |

---

## 6. Integration Code Examples

### 5a. Creating an Export
To trigger a new regulatory export (e.g. for tax filing), submit a `POST` request with the required details and an idempotency key:

```bash
curl -X POST http://localhost:8098/v1/exports \
  -H "Authorization: Bearer <JWT>" \
  -H "X-Tenant-ID: 10000000-0000-0000-0000-000000000001" \
  -H "X-Brand-ID: 20000000-0000-0000-0000-000000000001" \
  -H "Idempotency-Key: export-tx-2026-q1" \
  -H "Content-Type: application/json" \
  -d '{
    "export_type": "TAX_FILING",
    "jurisdiction_code": "GBR",
    "report_period": "2026-Q1",
    "data_residency_region": "eu-west-2",
    "source_ids": ["inv-001", "inv-002"]
  }'
```

**Response (201 Created):**
```json
{
  "export_id": "e0000000-0000-0000-0000-000000000006",
  "tenant_id": "10000000-0000-0000-0000-000000000001",
  "brand_id": "20000000-0000-0000-0000-000000000001",
  "data_residency_region": "eu-west-2",
  "jurisdiction_code": "GBR",
  "export_type": "TAX_FILING",
  "report_period": "2026-Q1",
  "status": "GENERATING",
  "source_ids": ["inv-001", "inv-002"],
  "created_at": "2026-06-19T15:40:00Z",
  "updated_at": "2026-06-19T15:40:00Z",
  "version": 1
}
```

### 5b. Transitioning to Ready
Once the file is generated, the processing engine marks the export as `READY` with a reference to the storage location and the cryptographic signature:

```bash
curl -X POST http://localhost:8098/v1/exports/e0000000-0000-0000-0000-000000000006/ready \
  -H "Authorization: Bearer <JWT>" \
  -H "X-Tenant-ID: 10000000-0000-0000-0000-000000000001" \
  -H "Content-Type: application/json" \
  -d '{
    "storage_ref": "gs://zoikonex-reports/GBR/2026-Q1/tax-filing.xml",
    "signing_key_id": "key/reporting/signing/v1",
    "signature": "3045022100e47ab...",
    "evidence_id": "EV-006-GBR-Q1-2026",
    "policy_version_id": "policy/reporting/v1.2"
  }'
```

**Response (200 OK):**
```json
{
  "export_id": "e0000000-0000-0000-0000-000000000006",
  "tenant_id": "10000000-0000-0000-0000-000000000001",
  "brand_id": "20000000-0000-0000-0000-000000000001",
  "data_residency_region": "eu-west-2",
  "jurisdiction_code": "GBR",
  "export_type": "TAX_FILING",
  "report_period": "2026-Q1",
  "status": "READY",
  "storage_ref": "gs://zoikonex-reports/GBR/2026-Q1/tax-filing.xml",
  "signing_key_id": "key/reporting/signing/v1",
  "signature": "3045022100e47ab...",
  "evidence_id": "EV-006-GBR-Q1-2026",
  "policy_version_id": "policy/reporting/v1.2",
  "created_at": "2026-06-19T15:40:00Z",
  "updated_at": "2026-06-19T15:42:00Z",
  "version": 2
}
```

## FCC SIM-change record (47 CFR 64.2010(h)(8); D08, backend #196)

`POST /v1/fcc/sim-change-metrics` reads each figure from the domain that owns it,
with the **caller's own token**, for the caller's tenant:

| Figure | Source |
|---|---|
| SIM-change requests received, allowed, denied (by reason) | customer-account `GET /v1/protection-requests/summary` |
| Carrier outcomes: succeeded, refused by protection, failed, pending | integration-ecosystem `GET /v1/sim-change-outcomes` |
| Confirmed fraudulent changes, customer complaints, mean remediation time | fraud-risk `GET /v1/fraud-cases/sim-swap-metrics` |
| Measures in effect in the period, with their dates | customer-account `GET /v1/protection-measures` (SIM_CHANGE or BOTH) |

- The caller therefore needs `reporting:write`, `customer:line-protection:read`,
  `fraud:read` and tenant access to integration-ecosystem (a tenant admin has all).
- If any source cannot be read, **no report is made** (`502 SOURCE_UNAVAILABLE`):
  a partial report would show missing figures as zeros.
- The report is kept as a `READY` export of type `FCC_SIM_CHANGE_METRICS` with its
  exact JSON in `reporting.export_contents` and its SHA-256; `source_ids` lists every
  request, invocation, fraud case and measure counted. Contents are never changed or
  deleted (the rule asks for at least three years).
- **Not signed yet**: the platform has no export signing key, so `signature` is empty.
- Period: requests and calls created, and fraud cases detected, in `[from, to)`.

## Monthly figures by email (issue #114)

From the 2nd of each month (UTC) the service looks every hour for brands with the
email on, reads last month from billing (`GET /v1/billing-month`) and ordering
(`GET /v1/order-month`), and sends each address one zip with `money-YYYY-MM.csv` and
`orders-YYYY-MM.csv`. Totals only; the group's own lines are left out.

- One row per month and address, so nobody gets a month twice.
- `FAILED` is tried again, 5 times at most. `REFUSED` (the mail server said no for good)
  and `UNKNOWN` (it did not say, so the message may have arrived) are not.
- Nothing is sent when a figure cannot be read: log alert `MONTHLY_MAIL_NOT_SENT`, tried
  again in an hour. A month missed for a whole month is not caught up; download it in the
  console.
- Events: `reporting.monthly_mail.settings_changed.v1`, `reporting.monthly_mail.attempted.v1`.
  Neither names an address.

## Permissions

A route that needs a permission answers `403 FORBIDDEN` when the token's `roles` claim lacks it. `GET /v1/exports*` needs `reporting:read`; every `POST /v1/exports*` route needs `reporting:write`. A tenant admin (`role_tenant_admin`) or platform admin passes every check. A granted action pattern such as `reporting:*` also passes. Matching uses identity-tenancy's rules (exact, `*`, or `prefix:*` on `:` boundaries), so a role whose name merely mentions the domain does not.
