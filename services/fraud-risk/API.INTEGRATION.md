# fraud-risk — Frontend API Integration Guide

Detects and manages fraud cases, risk signals and fraud rules for the ZoikoNex
platform (ZN-ADR Domain 16). Separate engine from Revenue Assurance — Fraud
detects **abuse**, Revenue Assurance detects **leakage**. For seeded data and
request bodies see [`seed/SEED.md`](seed/SEED.md).

Invariants:
- **Auth via identity-tenancy.** Bearer JWT; tenant/brand from the token, never
  a header. `/health` is public.
- **AI guardrail (ZN-ADR).** `recommended_action` is advisory only. No fraud
  service directly suspends accounts, issues refunds or approves KYC.
- **State machines.** Cases and rules each have a lifecycle; illegal transitions
  return 409/422.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8090` |
| Token issuer | identity-tenancy `http://localhost:8080` |

## 2. Configuration (environment variables)

See [`.env.example`](.env.example) for a ready-to-copy template. All values
below are read by `internal/config/config.go` unless noted otherwise.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `POSTGRES_DSN` | Yes (no default — fails closed) | — | fraud-risk's own Postgres schema (Domain 16). |
| `ALLOW_INSECURE_DB` | No | `false` | Only `"true"` permits `sslmode=disable` locally; must stay `false` in staging/prod. |
| `GRPC_ADDR` | No | `:50061` | Internal gRPC bind address. |
| `HTTP_ADDR` | No | `:8090` | REST gateway bind address. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS origins. |
| `IDENTITY_JWKS_URL` | No (but see `ALLOW_DEV_JWT`) | empty | identity-tenancy JWKS endpoint used to verify RS256 JWTs. |
| `JWT_EXPECTED_ISSUER` | No | empty | Optional `iss` claim check; empty skips validation. |
| `JWT_EXPECTED_AUDIENCE` | No | empty | Optional `aud` claim check; empty skips validation. |
| `ALLOW_DEV_JWT` | No | `false` | Must be `"true"` to allow a self-signed dev JWT when `IDENTITY_JWKS_URL` is empty. Never set in staging/prod (auth bypass risk). |
| `IDENTITY_URL`, `IDENTITY_TOKEN_URL`, `PII_CLIENT_ID`, `PII_CLIENT_SECRET` | No | empty | The personal data vault, with scopes `platform:pii:store` and `platform:pii:read:customer_care`. Unless all four are set, no public fraud report is taken. |
| `TRUSTED_PROXY_CIDRS` | No | empty | Our own proxies, which may name the sender's address. |
| `REDIS_ADDR` | No | `localhost:6379` | Redis connection address. |
| `REDIS_PASSWORD` | No | empty | Redis auth password. |
| `AI_SCORER_URL` | No | empty | External AI fraud-scoring endpoint; empty = no scoring: signals are stored `UNSCORED` (null score, reason recorded) for manual review.  |
| `AI_SCORER_TIMEOUT` | No | `5s` | Timeout for AI scorer HTTP calls (Go duration syntax). |
| `KAFKA_BROKERS` | No | empty | Comma-separated broker list; empty disables the outbox poller/consumer (dev mode). |
| `KAFKA_GROUP_ID` | No | `fraud-risk-consumer` | Kafka consumer group id. |
| `KAFKA_CONSUMER_TOPICS` | No | built-in default topic list | Comma-separated override of consumed topics. |
| `OUTBOX_POLL_INTERVAL` | No | `2s` | Transactional outbox drain interval (Go duration syntax). |
| `OUTBOX_BATCH_SIZE` | No | `50` | Max outbox rows relayed per poll cycle. |
| `AUTO_ESCALATION_THRESHOLD` | No | `85` | AI risk score (0-100) that triggers auto-escalation to a human/workflow review — escalation only, never a direct account action (AI governance guardrail). |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No | empty | OTLP collector endpoint for tracing; read by the shared `platform/telemetry` package, not `config.go`. Empty disables exporting. |

## 3. Auth — federated

Verifies RS256 JWTs against identity-tenancy's JWKS (`IDENTITY_JWKS_URL` on the
backend). Mint a dev token:

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → Bearer against :8090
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
| 404 | `NOT_FOUND` | Resource doesn't exist |
| 409 | `STATE_CONFLICT` | Illegal lifecycle transition |
| 409 | `CONCURRENCY_CONFLICT` | Optimistic lock mismatch (retryable) |
| 410 | `RESOURCE_DELETED` | Operation on a soft-deleted case |
| 500 | `INTERNAL_ERROR` | Transient (`retryable: true`) |

## 5. Lifecycles (why you get 409)

- **Fraud case:** `OPEN → INVESTIGATING → ESCALATED → RESOLVED / FALSE_POSITIVE → CLOSED`.
- **Fraud rule:** `DRAFT → ACTIVE → DISABLED → ARCHIVED`.
- Risk signals are append-only.

## 6. Endpoints

### 5.1 Fraud Cases

#### `POST /v1/fraud-cases`
Open a new fraud case.
```json
{
  "case_type": "SIM_SWAP_FRAUD",
  "description": "Subscriber reported SIM swap they did not initiate.",
  "risk_score": 88,
  "customer_id": "uuid (optional)",
  "subscriber_id": "uuid (optional)",
  "account_id": "uuid (optional)",
  "report_channel": "CUSTOMER_REPORT"
}
```
`report_channel` (how the case came in): `CUSTOMER_REPORT` · `AGENT` · `RULE_ENGINE` · `AI_MODEL` · `CARRIER` · `OTHER`.
**Required for `SIM_SWAP_FRAUD`** (400 otherwise); optional for other types. A
`SIM_SWAP_FRAUD` case opened from `CUSTOMER_REPORT` counts as a customer complaint
in the FCC SIM-change record.

`case_type`: `USAGE_ABUSE` · `IDENTITY_FRAUD` · `PAYMENT_FRAUD` · `ROAMING_FRAUD` · `INTERNAL` · `ACCOUNT_TAKEOVER` · `SIM_SWAP_FRAUD` · `SUBSCRIPTION_FRAUD`

Returns **201** with the created fraud case object.

---

#### `GET /v1/fraud-cases`
List cases for the tenant. Query params: `status`, `case_type`, `risk_level`, `page_size` (default 50), `cursor`.
Returns `{ data: [...], next_cursor: "..." }`.

#### `GET /v1/fraud-cases/dashboard`
Returns `{ status_counts: { OPEN: n, INVESTIGATING: n, ... } }`.

#### `GET /v1/fraud-cases/sim-swap-metrics?from=&to=`
FCC SIM-change record figures (47 CFR 64.2010(h)(8); D08, backend #196) for
`SIM_SWAP_FRAUD` cases **detected** in `[from, to)` (RFC 3339). Scope `fraud:read`.
```json
{
  "cases_opened": 4, "complaints": 2, "confirmed_fraudulent": 2, "undecided": 1,
  "mean_remediation_seconds": 10800, "case_ids": ["uuid", "..."]
}
```
`complaints`: opened from `CUSTOMER_REPORT`. `mean_remediation_seconds`: detection
to resolution over confirmed cases that are resolved; `null` when there are none.

#### `GET /v1/fraud-cases/{id}`
Returns the fraud case. **404** if not found.

#### `GET /v1/fraud-cases/{id}/signals`
Returns `{ data: [...] }` — all risk signals linked to this case.

---

#### `GET /v1/customer-records/{id}/fraud-cases`
**Service only**: scope `platform:fraud:customer-record`, tenant in `X-Tenant-ID`. Answer
`{cases: [{id, case_type, status, detected_at}]}`, 50 at most, for the customer page. It
does not say what is suspected.

---

#### `POST /v1/open-case-checks`
**Service only**: scope `platform:fraud:case-check`, tenant in `X-Tenant-ID`. Body
`{account_id, customer_id}`, answer `{held}`: true when either has an open case. The
missed-payment schedule asks it before a line is suspended or cancelled. It never says
which case or why.

---

#### `POST /v1/fraud-cases/{id}/investigate`
Transition `OPEN → INVESTIGATING`.
```json
{ "assigned_to": "analyst@acme.com" }
```

#### `POST /v1/fraud-cases/{id}/escalate`
Transition `INVESTIGATING → ESCALATED`.
```json
{ "reason": "Requires senior review." }
```

#### `POST /v1/fraud-cases/{id}/resolve`
Transition `INVESTIGATING` or `ESCALATED → RESOLVED`.
```json
{
  "resolution_notes": "Confirmed SIM swap. Account suspended.",
  "recommended_action": "Blacklist IMEI",
  "fraud_confirmed": true
}
```
> `fraud_confirmed` is the investigator's finding. **Required to resolve a
> `SIM_SWAP_FRAUD` case** (400 otherwise). Only `true` counts as a successful
> fraudulent SIM change in the FCC record. A false positive records `false`.
> `recommended_action` is advisory only — it records the AI/analyst suggestion.
> Governed workflow must execute the actual account action.

#### `POST /v1/fraud-cases/{id}/false-positive`
Transition `INVESTIGATING` or `ESCALATED → FALSE_POSITIVE`.
```json
{ "reason": "Subscriber confirmed the port-out." }
```

#### `POST /v1/fraud-cases/{id}/close`
Transition `RESOLVED` or `FALSE_POSITIVE → CLOSED`.
```json
{}
```

#### `PATCH /v1/fraud-cases/{id}/risk-score`
Update the risk score (0–100) at any active stage.
```json
{ "risk_score": 95 }
```

---

### 5.2 Risk Signals

#### `POST /v1/risk-signals`
Ingest a risk signal (append-only).
```json
{
  "fraud_case_id": "uuid (optional — links signal to a case)",
  "signal_source": "AI_MODEL",
  "signal_type": "SIM_SWAP_ALERT",
  "signal_score": 91,
  "raw_signal": { "event": "port_out_request", "ip": "203.0.113.55" },
  "model_id": "fraud-scorer-v2",
  "model_version": "2.1.0",
  "model_confidence": 0.913,
  "model_explanation": "High velocity PIN failures followed by new device fingerprint."
}
```
`signal_source`: `USAGE_ANOMALY` · `VELOCITY_CHECK` · `AI_MODEL` · `RULE_ENGINE` · `MANUAL` · `EXTERNAL_FEED` · `PAYMENT_PATTERN` · `SIM_SWAP_ALERT`

> AI signals **must** include `model_id`, `model_version`, `model_confidence`, and `model_explanation`.

Returns **201** with the created signal.

Signals from the event pipeline carry `scoring_status`: `SCORED`, or `UNSCORED` when the
AI scorer failed or `AI_SCORER_URL` is unset. An `UNSCORED` signal has **no score**
(stored NULL, never 0) and a `scoring_failure_reason`. Treat it as "needs a person",
never as low risk. Unscored signals are left out of the aggregate case score.

#### `GET /v1/risk-signals`
List all signals for the tenant. Query params: `page_size` (default 50), `cursor`.
Returns `{ data: [...], next_cursor: "..." }`.

---

### 5.3 Fraud Rules

#### `POST /v1/fraud-rules`
Create a new rule (starts in `DRAFT`).
```json
{
  "name": "PIN Failure Velocity",
  "description": "Flags 3+ PIN failures in 5 minutes.",
  "rule_type": "VELOCITY",
  "config_json": "{\"max_count\": 3, \"window_seconds\": 300}",
  "output_type": "RISK_SCORE",
  "output_score": 75
}
```
`rule_type`: `VELOCITY` · `THRESHOLD` · `PATTERN` · `GEOFENCE` · `BLACKLIST`

Returns **201** with the created rule.

#### `GET /v1/fraud-rules`
List all rules for the tenant. Query params: `page_size`, `cursor`.

#### `GET /v1/fraud-rules/active`
Returns `{ data: [...] }` — rules with `status = ACTIVE` only.

#### `GET /v1/fraud-rules/{id}`
Returns the rule. **404** if not found.

#### `PUT /v1/fraud-rules/{id}`
Update rule config (only allowed in `DRAFT` or `DISABLED`).
```json
{
  "name": "Updated Name",
  "description": "...",
  "config_json": "{\"max_count\": 5}",
  "output_type": "RISK_SCORE",
  "output_score": 80
}
```

#### `POST /v1/fraud-rules/{id}/activate`
Transition `DRAFT → ACTIVE`.
```json
{}
```

#### `POST /v1/fraud-rules/{id}/disable`
Transition `ACTIVE → DISABLED`.
```json
{}
```

#### `POST /v1/fraud-rules/{id}/archive`
Transition `DISABLED → ARCHIVED`.
```json
{}
```

---

### 5.4 Public fraud reports

A free form per brand (47 CFR 64.2010(h), 52.37). Page: `/report-fraud/{form_id}` in the console site.
The two public routes need no token; the form names the tenant and brand.

| Route | Needs | Answer |
|---|---|---|
| `GET /v1/public/fraud-report-forms/{form_id}` | nothing | `200 {brand_name, help_phone, help_email, accepting}`; `404` when closed |
| `POST /v1/public/fraud-report-forms/{form_id}/reports` | nothing | `201 {reference}`; the same `submission_id` again gives the same reference |
| `GET /v1/fraud-report-forms` | `fraud:read` | `200 {forms}` |
| `PUT /v1/fraud-report-forms/{brand_id}` `{brand_name, help_phone, help_email, enabled}` | `fraud:write` | `200` the form |
| `GET /v1/fraud-cases/{id}/report` | `fraud:read` | `200` the report, no personal details; `404` when the case is not from the form |
| `GET /v1/fraud-cases/{id}/report/contact` | `fraud:write` | `200 {name, phone, email, line}`; who looked is recorded first |
| `POST /v1/fraud-cases/{id}/report/documents-given` | `fraud:write` | `200`; `409` when not asked for or already given |

- Report body: `submission_id` (UUID made by the page), `kind` (`SIM_CHANGE`, `PORT_OUT`, `ACCOUNT_ACCESS`, `PAYMENT`,
  `IDENTITY`), `name`, `phone` and/or `email`, `line` (required for the first two), `happened_on`, `details`, `documents_wanted`.
- Name, phone, email and the number concerned are kept only in the personal data vault, under `submission_id`. They are not
  linked to a customer record, so erasing a customer does not erase them.
- The case has no customer: the sender is not verified. It cannot hold up anything on an account.
- Limits: 5 an hour from one address, 60 an hour for one form (`429 RATE_LIMITED`). They are counted in memory. Behind a
  proxy the address is known only when `TRUSTED_PROXY_CIDRS` names it; otherwise only the form's limit applies.
- `503 UNAVAILABLE`: the vault did not answer. Nothing was taken, and the page shows the brand's phone and email.

## 7. Gotchas

1. **No `X-Tenant-Id` header** — tenant is bound to the JWT.
2. **Need identity-tenancy running** for any authenticated call.
3. **Risk signals are append-only** — no update or delete endpoints.
4. **Lifecycle actions are state-sensitive** — e.g. you can only `investigate`
   an `OPEN` case; otherwise 409.
5. **AI guardrail** — `recommended_action` is advisory. Frontend should label
   it clearly as a suggestion and route actual actions through a governed workflow.
6. **Fraud ≠ Revenue Assurance** — this service detects abuse patterns; leakage
   detection lives in `revenue-assurance` (`:8087`).

## 8. Smoke-test

```bash
cd services/fraud-risk
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```

## Risk signals and cases

A risk signal scored from an event is linked to the newest case that is still open (`OPEN`, `INVESTIGATING` or `ESCALATED`) about the same subject named in the event payload: `subscriber_id` first, then `account_id`, then `customer_id` (UUIDs only). With no such case the signal stays unlinked; signals never open cases. When a linked signal scores at or above the triage threshold, an `OPEN` case moves to `INVESTIGATING`, and a score of 90 or more escalates it. The signal event carries `fraud_case_id`.

## Permissions

A route that needs a permission answers `403 FORBIDDEN` when the token's `roles` claim lacks it. `GET` routes need `fraud:read`; every `POST`/`PUT`/`PATCH` route needs `fraud:write`. A tenant admin (`role_tenant_admin`) or platform admin passes every check. A granted action pattern such as `fraud:*` also passes. Matching uses identity-tenancy's rules (exact, `*`, or `prefix:*` on `:` boundaries), so a role whose name merely mentions the domain does not.

## Actor fields

`created_by` / `updated_by` are recorded from the authenticated caller (the token's `sub`). The same fields in a request body are ignored, and a token without a subject is refused with `401`.
