# integration-ecosystem — Frontend API Integration Guide

Everything the frontend needs to integrate with the Integration Ecosystem service.
For seeded test data and per-endpoint bodies, see [`seed/SEED.md`](seed/SEED.md).
Live API docs: **http://localhost:8097/swagger**.

This service owns the **connector registry** (external provider adapters) and the
**dead-letter queue (DLQ)** for failed external deliveries (domain 18). Invariants:

- **Credentials live in Vault.** The API accepts and stores only a
  `vault_credential_path` — never a plaintext secret, key, or token.
- **Tenant from the token.** `tenant_id`/`brand_id` come from the JWT, never a
  header or body.
- **Ownership boundary.** This service does not own the business truth that flows
  through connectors — that belongs to the consuming domains.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8097` |
| Token issuer (identity-tenancy) | `http://localhost:8080` |
| Protocol | JSON over HTTP/1.1 |
| gRPC `:50067` | **Internal only — do NOT call from the browser.** |

---

## 2. Configuration

Env vars read by `internal/config/config.go`, `internal/delivery/http/jwt.go`
and `seed/main.go`. See [`.env.example`](.env.example) for a copyable
starting point — never commit real values from `.env`.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `HTTP_ADDR` | No | `:8097` | REST gateway bind address. |
| `GRPC_ADDR` | No | `:50067` | Internal gRPC bind address (do not expose publicly). |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `POSTGRES_DSN` | **Yes** | — | Connector registry / DLQ database DSN. No insecure default — service fails closed at boot if unset or if it uses `sslmode=disable` without `ALLOW_INSECURE_DB=true` (CLAUDE.md §15). |
| `ALLOW_INSECURE_DB` | No | `false` | Dev-only opt-in to allow `sslmode=disable` on `POSTGRES_DSN`. |
| `DATABASE_URL` | No | — | Fallback DSN read only by `seed/main.go` when `POSTGRES_DSN` is unset. |
| `IDENTITY_JWKS_URL` | No | `""` | JWKS endpoint of identity-tenancy used to verify RS256 JWTs. Empty triggers the self-signed dev fallback (see `ALLOW_DEV_JWT`). |
| `JWT_EXPECTED_ISSUER` | No | `""` | Optional expected `iss` claim check; empty = not validated. |
| `JWT_EXPECTED_AUDIENCE` | No | `""` | Optional expected `aud` claim check; empty = not validated. |
| `ALLOW_DEV_JWT` | No | `false` | Must be `true` to allow self-minted/self-trusted JWTs when `IDENTITY_JWKS_URL` is empty. Fails closed otherwise (auth-bypass guard) — local dev only. |
| `KAFKA_BROKERS` | No | `""` | Comma-separated Kafka broker list for the transactional outbox relay (P1-10). Empty disables publish + the optional Kafka health check. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No | `""` | OTLP HTTP trace exporter endpoint. Empty = traces print to stdout. |

---

## 3. Auth — federated, no login endpoint here

This service **verifies** RS256 JWTs issued by identity-tenancy against its JWKS
(`IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`, set on the backend).

| Header | When | Format |
|---|---|---|
| `Authorization: Bearer <token>` | Every route except `/health`, `/swagger*` | JWT from identity-tenancy |
| `X-Correlation-ID: <uuid>` | Optional | Echoed back; auto-generated if omitted |
| `Idempotency-Key: <key>` | Optional, on mutations | Replayed key → `409 IDEMPOTENCY_KEY_USED` |

Missing/invalid token → `401`. Mint a dev/admin token:

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
```

---

## 4. State machines

```
Connector:  DRAFT ──activate──▶ ACTIVE ──suspend──▶ SUSPENDED ──retire──▶ RETIRED
                                   ▲___________________│  (activate = reactivate)

DLQ record: PENDING ──reprocess──▶ REPROCESSED
                    ↘ write-off ──▶ WRITTEN_OFF
```

Reprocess and write-off are valid only from `PENDING`; any other transition → `422`.

---

## 5. Endpoints

All `/v1` routes require `Authorization: Bearer <token>`.

### Connectors
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/connectors` | `{connector_name, connector_type, provider_name, auth_type, vault_credential_path, base_url?, api_version?, health_check_url?, contract_version?, timeout_ms?, rate_limit_per_minute?, retry_policy?, brand_id?, data_residency_region?}` | `201 {connector_id}` (DRAFT) |
| `GET /v1/connectors` | `?connector_type&status` | `200 {connectors}` |
| `GET /v1/connectors/{id}` | — | `200` · `404` |
| `POST /v1/connectors/{id}/activate` | — | `200` ACTIVE · `422` |
| `POST /v1/connectors/{id}/suspend` | `{reason?}` | `200` SUSPENDED · `422` |
| `POST /v1/connectors/{id}/retire` | — | `200` RETIRED · `422` |

`connector_type` ∈ `TAX_PROVIDER`, `PAYMENT_GATEWAY`, `MOBILE_MONEY`,
`ILD_CARRIER`, `ESIM_RSP`, `KYC_VENDOR`, `ROAMING_CLEARING`, `DEVICE_PROTECTION`,
`CRM`, `ERP`, `ANALYTICS`. `auth_type` ∈ `OAUTH2_CLIENT_CREDENTIALS`, `API_KEY`,
`MTLS`, `HMAC`.

**`base_url` is what makes a connector callable.** Registered without it, a
connector is a catalogue entry that `POST /v1/connectors/{id}/invoke` will reject
with `409 CONNECTOR_NOT_INVOCABLE`. `retry_policy` is
`{max_attempts, backoff_seconds, backoff_type}` where `backoff_type` ∈ `FIXED`,
`EXPONENTIAL`.

### Capability matrix — which operations a connector exposes

A caller names an **operation**, never a URL or an HTTP method. Those come from
this registry, which is therefore an allow-list: nothing can be invoked that an
operator has not registered here.

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `POST /v1/connectors/{id}/operations` | `integration:connector:write` | `{operation_name, http_method, path_template, static_headers?, timeout_ms?, is_retryable?, description?}` | `201 {operation}` (UNCERTIFIED) |
| `GET /v1/connectors/{id}/operations` | tenant | — | `200 {operations}` |
| `POST /v1/operations/{id}/certify` | `integration:connector:certify` | `{status}` | `200 {operation}` |
| `DELETE /v1/operations/{id}` | `integration:connector:write` | — | `204` |

`path_template` must be rooted at `/` and may contain `{placeholders}` filled from
the caller's `path_params`. Templates containing `..`, `//`, a scheme or a
backslash are rejected — the target host can only ever be the connector's own.

`status` follows the v2.2 §11 gate: `UNCERTIFIED` → `SANDBOX_PASSED` →
`CERTIFIED`, with `REVOKED` available from any state. While
`REQUIRE_CONNECTOR_CERTIFICATION=true` (the default) only `CERTIFIED` operations
may be invoked; `SANDBOX_PASSED` is deliberately not enough.

Set `is_retryable: false` for any operation that is not safe to repeat — charging
a card, activating a SIM. Retrying one of those after an ambiguous timeout
double-charges a customer, so the gateway attempts it exactly once and does not
queue it for DLQ replay.

### Outbound invocation — call a provider through ZoikoNex

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `POST /v1/connectors/{id}/invoke` | `integration:connector:invoke` | `{operation, path_params?, query?, headers?, payload?}` | `200` · `502` on provider failure |
| `GET /v1/invocations` | tenant | `?connector_id&limit` | `200 {invocations}` |

```bash
curl -X POST "$BASE/v1/connectors/$CONNECTOR_ID/invoke" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -d '{"operation":"calculate_tax","payload":{"jurisdiction":"US-CA","amount":"0.35"}}'
```

Response carries `invocation_id`, `provider`, `status`, `outcome`, `attempts`,
`duration_ms`, the provider's `response`, and `dlq_id` when a terminal failure was
queued for replay. The credential is resolved server-side from the connector's
vault path and never appears in the request or the response.

`Authorization`, `Cookie`, `Host`, framing headers and any `X-ZoikoNex-*` header
supplied in `headers` are stripped: a caller must not be able to override the
resolved credential or inject a second header through a CRLF.

Every attempt is written to `integration.connector_invocations` with its
correlation id, latency, attempt count and outcome. Request and response **bodies
are not stored** — only sizes, status and a truncated error (P0-7).

### Outbound webhooks — the TMF688 hub

So a tenant is told when something happens rather than polling for it. Direction
is ZoikoNex → tenant; inbound provider webhooks are a different mechanism and live
in the payments service.

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `POST /v1/hub` | tenant | `{callback_url \| callback, event_types? \| query?, description?}` | `201 {subscription_id, signing_secret, …}` |
| `GET /v1/hub` | tenant | `?status` | `200 {subscriptions}` |
| `GET /v1/hub/{id}` | tenant | — | `200` · `404` |
| `PATCH /v1/hub/{id}` | tenant | `{status}` — `ACTIVE` or `PAUSED` | `200 {subscription}` |
| `DELETE /v1/hub/{id}` | tenant | — | `204` |
| `POST /v1/hub/{id}/rotate-secret` | tenant | — | `200 {signing_secret}` |
| `GET /v1/webhooks/deliveries` | tenant | `?subscription_id&status&limit` | `200 {deliveries}` |
| `POST /v1/events/publish` | `integration:events:publish` | platform event envelope | `202 {queued_deliveries, …}` |

`event_types` is an exact-match list; a trailing `*` gives a prefix match
(`billing.*`). Omit it to receive everything. `callback_url` must be `https`
with no embedded credentials.

**The `signing_secret` is returned once, at registration or rotation, and is not
retrievable afterwards.** Rotation invalidates the previous secret immediately.

**Verifying a delivery.** Each POST carries:

| Header | Meaning |
|---|---|
| `X-ZoikoNex-Signature` | `t=<unix>,v1=<hex hmac-sha256>` over `"<t>.<raw body>"` |
| `X-ZoikoNex-Event-Id` | Dedupe on this — retries may cross a slow success |
| `X-ZoikoNex-Event-Type` | Route without parsing the body |
| `X-ZoikoNex-Delivery-Id` | Matches a row in `GET /v1/webhooks/deliveries` |
| `X-ZoikoNex-Attempt` | 1 on first delivery, higher on a retry |

Check that `t` is recent (5 minutes is the reference tolerance) **before**
comparing the digest, and compare in constant time. The timestamp is inside the
signed material precisely so a captured delivery cannot be replayed indefinitely.

**Delivery guarantees.** At-least-once. Six attempts on a fixed backoff schedule
(30s, 2m, 5m, 15m, 30m), then `DEAD_LETTERED` and handed to the DLQ where
`POST /v1/dlq/{id}/reprocess` can replay it. A 4xx that is not `408`/`425`/`429`
terminates immediately — it will not succeed on retry. A subscription is
auto-paused after 20 consecutive failures; resuming it with
`PATCH /v1/hub/{id}` resets the counter and releases the held backlog.

### DLQ
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/dlq` | `{connector_id, event_type, payload_json, failure_reason}` | `201 {dlq_id}` (PENDING) |
| `GET /v1/dlq` | — | `200 {records}` (pending) |
| `GET /v1/dlq/{id}` | — | `200` · `404` |
| `POST /v1/dlq/{id}/reprocess` | — | `200` REPROCESSED · `422` |
| `POST /v1/dlq/{id}/write-off` | — | `200` WRITTEN_OFF · `422` |

---

## 6. Error envelope

```json
{ "code": "VALIDATION_ERROR", "message": "invalid connector state transition", "details": {}, "correlation_id": "…", "retryable": false }
```

| HTTP | `code` | Meaning |
|---|---|---|
| `400` | `INVALID_INPUT` | Malformed body, bad path template, unsafe path param, invalid callback URL. |
| `401` | `UNAUTHORIZED` | Missing/invalid token. |
| `403` | `INSUFFICIENT_SCOPE` | Caller lacks the scope for this route. |
| `403` | `NOT_CERTIFIED` | Operation is not `CERTIFIED`, or has been `REVOKED`. |
| `404` | `NOT_FOUND` | No such connector / operation / subscription / DLQ record. |
| `404` | `OPERATION_NOT_REGISTERED` | Not in the capability matrix for this connector. |
| `409` | `IDEMPOTENCY_KEY_USED` | Replayed `Idempotency-Key`. |
| `409` | `CONNECTOR_NOT_INVOCABLE` | Connector is not ACTIVE, or has no `base_url`. |
| `422` | `VALIDATION_ERROR` | Invalid transition or validation failure (e.g. unknown connector_type, missing vault path). |
| `429` | `RATE_LIMITED` | Refused by the connector's own `rate_limit_per_minute`, before dialling. |
| `500` | `INTERNAL_ERROR` | Unexpected fault (`retryable: true`). |
| `501` | `UNSUPPORTED_AUTH` | `OAUTH2_CLIENT_CREDENTIALS` / `MTLS` — see §8. |
| `502` | `PROVIDER_UNREACHABLE` | Reached us fine; the upstream provider failed. |

---

## 7. Quick verification

```bash
bash ./scripts/smoke_test.sh    # expect: ✔ All N endpoint checks passed.
```

---

## 8. Feature flags — both new subsystems are opt-in

Neither the outbound gateway nor outbound webhooks turn themselves on. Each needs a
secret that did not exist before this feature, and an environment without it keeps
serving the connector registry and the DLQ rather than refusing to boot:

| Subsystem | Requires | If absent |
|---|---|---|
| Connector invocation | `VAULT_ADDR` (+ `VAULT_TOKEN`), or `ALLOW_DEV_CREDENTIALS=true` in dev | `POST /v1/connectors/{id}/invoke` and `GET /v1/invocations` answer `503 GATEWAY_NOT_CONFIGURED` |
| Outbound webhooks | `WEBHOOK_SECRET_ENC_KEY` (32 bytes, hex or base64) | `/v1/hub*`, `/v1/webhooks/deliveries` and `/v1/events/publish` answer `503 WEBHOOKS_NOT_CONFIGURED`; the dispatcher does not start |

Startup logs a warning naming the missing variable, so a disabled subsystem is
visible rather than silent. A *bad* value is still fatal at boot — that is
misconfiguration, not absent configuration.

---

## 9. Known limitations

Stated plainly so nobody discovers them in production:

- **`OAUTH2_CLIENT_CREDENTIALS` and `MTLS` connectors return `501`.** Both need
  more than a header: OAuth2 needs a per-connector token cache with expiry and
  refresh (without one, every call mints a token and the provider throttles the
  token endpoint), and mTLS needs a per-connector TLS client rather than the shared
  pool. `API_KEY` and `HMAC` are complete. Failing loudly beats a half
  implementation that passes a smoke test and breaks under load.
- **Rate limiting is per process.** `rate_limit_per_minute` is enforced by an
  in-process token bucket, so with *N* replicas the effective ceiling is
  *limit × N*. A shared (Redis) bucket is the next step; the interface does not
  change when it lands.
- **Fan-out is invoked over HTTP, not consumed from Kafka.** Domains call
  `POST /v1/events/publish`. Wiring the dispatcher directly to the event backbone
  would remove that hop, and is the natural follow-up.
- **Platform-owned connectors do not exist yet.** Every connector is
  tenant-owned (`connectors.tenant_id NOT NULL`). The shared "Zoiko holds the
  provider contract, tenants are granted access with a quota" model needs an owner
  scope, a grants table and per-grant metering — a commercial decision as much as a
  technical one, so it is deliberately not built here.
- **Secret rotation has no overlap window.** A rotated signing secret invalidates
  the previous one immediately. Supporting both for a grace period needs a second
  ciphertext column.
- **`Idempotency-Key` replay returns `409`, not the cached response.** This is
  pre-existing behaviour of the service-wide idempotency middleware and applies to
  every mutating route, not just the gateway. P1-4 asks for the original response
  to be replayed, which needs the middleware to store responses rather than just
  keys — worth fixing centrally rather than per route.

See [`seed/SEED.md`](seed/SEED.md) for fixed IDs and copy-paste curl examples.
