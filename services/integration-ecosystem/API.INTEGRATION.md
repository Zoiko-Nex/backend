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
| `PUBLIC_CALLBACK_BASE_URL` | For provider callbacks | `""` | Externally reachable https base (e.g. `https://api.zoikonex.com`) used to compose the callback URL handed to the provider. Empty: only the path is returned. |
| `CALLBACK_TRUSTED_PROXY_CIDRS` | Behind a load balancer | `""` | Our own proxies. `X-Forwarded-For` (every line of it) is honoured only from these; otherwise the TCP peer is the source checked against an endpoint's allowlist. A catch-all range (`0.0.0.0/0`, `::/0`) is refused at startup. |
| `SUBSCRIBER_HASH_KEY` | For UAT / per-subscriber limits | `""` | ≥ 32-byte secret keying the HMAC under which MSISDN/ICCID are stored for test subscribers and per-subscriber rate limits. Unset: those checks refuse calls rather than pass them. Shorter than 32 bytes: fatal at boot. Rotating it invalidates registered test subscribers and in-flight rate buckets. |

---

## 3. Auth — federated, no login endpoint here

This service **verifies** RS256 JWTs issued by identity-tenancy against its JWKS
(`IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`, set on the backend).

| Header | When | Format |
|---|---|---|
| `Authorization: Bearer <token>` | Every route except `/health`, `/swagger*` | JWT from identity-tenancy |
| `X-Correlation-ID: <uuid>` | Optional | Echoed back; auto-generated if omitted |
| `Idempotency-Key: <key>` | **Required** on `POST /v1/connectors`, `…/callback-endpoints`, `…/activation-requests`, `…/invoke`, `/v1/providers/payments/*`, `/v1/providers/tax/*`, `/v1/events/publish`, `/v1/dlq/{id}/reprocess` (else `400 MISSING_IDEMPOTENCY_KEY`); ignored elsewhere | Scoped per tenant. A retry with the same key and request replays the recorded `2xx` with `Idempotent-Replay: true`; same key, different request → `422 IDEMPOTENCY_KEY_REUSED`; first request still running → `409 IDEMPOTENCY_IN_PROGRESS`; first request never finished (no answer after 15 minutes) → `409 IDEMPOTENCY_OUTCOME_UNKNOWN`. Invoke goes further — see Gateway. |
| `X-Tenant-ID: <uuid>`, `X-Brand-ID: <uuid>` | Platform admins only: a `role_platform_admin` or `Platform Owner` role **and** identity-tenancy's `platform_tenant: true` claim in the token. A role name alone is not honoured | Acts for that tenant/brand instead of the token's own. Ignored for anyone else. The super-admin console sends it on every call. A malformed value from a platform admin is refused — see below. |

Missing/invalid token → `401`.

**Platform-admin override.** It applies to every route that needs the token, which
is every route except `/health`, `/healthz`, `/swagger`, `/swagger/openapi.yaml`,
`POST /v1/webhooks/inbound/{connection_id}` and
`POST /v1/callbacks/{provider}/{endpoint_id}/{token}`. For a platform-admin caller:

- An identity display prefix (`ten_`, `tn_`, `brnd_`, `brand_`, …) is stripped
  from the header value first. What remains must be a UUID.
- `X-Tenant-ID` that is not a UUID → `400 INVALID_TENANT_OVERRIDE`
  (`"X-Tenant-ID must be a tenant UUID"`). `X-Brand-ID` that is not a UUID →
  `400 INVALID_BRAND_OVERRIDE` (`"X-Brand-ID must be a brand UUID"`). The token is
  checked first (`401`), then `X-Tenant-ID`, then `X-Brand-ID`. A refused request
  never reaches the route, so no scope, body or idempotency check runs. The body
  is `{code, message, retryable: false}`.
- An empty header means no override.

For any other caller the headers are ignored, whatever they contain, and never
cause an error.

**Override audit.** When an override makes the effective tenant or brand differ
from the token's (compared case-insensitively), the service writes one
`WARN`-level entry to its own structured application log, with message
`platform admin tenant override` and these fields:

| Field | Value |
|---|---|
| `audit_event` | `integration.auth.tenant_override` |
| `subject` | the token's `sub` |
| `token_tenant_id`, `token_brand_id` | tenant and brand from the token |
| `effective_tenant_id`, `effective_brand_id` | tenant and brand the request runs as |
| `method`, `path` | HTTP method and URL path (no query string) |
| `correlation_id` | the request's correlation id (`X-Correlation-ID`, or the generated one) |

Only these fields are logged, never the token itself. Nothing is written when the
headers are absent, ignored, refused, or name the token's own tenant and brand. The
entry exists only in the service log: no event, outbox row or database record is
produced.

Mint a dev/admin token:

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
```

---

## 4. State machines

```
Connector:  DRAFT ─▶ CONTRACTED ─▶ SANDBOX            (a SANDBOX activation request opens UAT)
            DRAFT | CONTRACTED | SANDBOX ─▶ CERTIFIED  (only the governed activation flow:
                                                         qualification, approvals, a checker)
            CERTIFIED ─activate─▶ ACTIVE ─suspend─▶ SUSPENDED ─activate─▶ ACTIVE
            ACTIVE | SUSPENDED | CERTIFIED ─▶ DECOMMISSIONING ─▶ ARCHIVED;  ─retire─▶ RETIRED

POST /v1/connectors/{id}/activate accepts only CERTIFIED or SUSPENDED.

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
| `POST /v1/connectors` | `{connector_name, connector_type, provider_name, auth_type, uat_mode?, connector_id?, base_url?, api_version?, health_check_url?, contract_version?, timeout_ms?, rate_limit_per_minute?, retry_policy?, brand_id?, data_residency_region?}` plus the §4.1 topology `{tenancy_mode?, contracting_entity?, credential_scope?, funds_flow_mode?, merchant_or_payee_role?, regulated_role?, data_processing_role?, revenue_presentation?, arrangement_version?}` (production activation is refused until all nine are set). The tenant comes from the token (or `X-Tenant-ID`), never the body; `vault_credential_path` is ignored — it is derived when a credential is submitted. `Idempotency-Key` required. | `201 {connector_id}` (DRAFT) |
| `GET /v1/connectors` | `?connector_type&status` | `200 {connectors}` |
| `GET /v1/connectors/{id}` | — | `200` · `404` |
| `GET /v1/connector-vocabulary` | — | `200 {connector_types, auth_types, tenancy_modes, credential_scopes, revenue_presentations, merchant_or_payee_roles, data_processing_roles, uat_modes, approval_roles, environments, subscriber_identifier_types}` — each a list of strings; the exact values the connector, activation and test-subscriber APIs accept, served from the lists validation uses. Build option lists from it, never from constants in the client. |
| `GET /v1/providers/catalog` | — | `200 {providers[{provider_name, label, name_prefix, source, connector_type, auth_type, base_url, api_version, timeout_ms, uat_mode, login_url?, token_url?, ships_reference_data}]}` — the fixed settings of each supported provider (today `nexus` and `transatel`). Build provider choices from it. Registering a connector for a listed provider fills any of these left out; a contradicting `connector_type` or `auth_type` is `422 VALIDATION_ERROR`. `base_url`, `api_version`, `uat_mode` and `timeout_ms` are defaults: a given value is kept (a provider may issue another host). |
| `POST /v1/connectors/{id}/activate` | — | `200` ACTIVE · `422` |
| `POST /v1/connectors/{id}/suspend` | `{reason?}` | `200` SUSPENDED · `422`. From `SANDBOX`, `CERTIFIED` or `ACTIVE`; every call is refused while suspended |
| `POST /v1/connectors/{id}/resume` | — | `200 {status}`, the state it was suspended from · `422`. Scope `integration:connector:activate` |
| `PATCH /v1/connectors/{id}/timeout` | `{timeout_ms}` (1000 to 50000) | `200` connector · `422`. Time limit of one provider call; the change is recorded |
| `POST /v1/connectors/{id}/retire` | — | `200` RETIRED · `422` |

`connector_type` ∈ `TAX_PROVIDER`, `PAYMENT_GATEWAY`, `MOBILE_MONEY`,
`ILD_CARRIER`, `ESIM_RSP`, `KYC_VENDOR`, `ROAMING_CLEARING`, `DEVICE_PROTECTION`,
`CRM`, `ERP`, `ANALYTICS`, `MVNE_PLATFORM`, `FIXED_BROADBAND`. `auth_type` ∈ `OAUTH2_CLIENT_CREDENTIALS`, `API_KEY`,
`MTLS`, `HMAC`, `JWT_PASSWORD_GRANT`. Both are required; nothing is defaulted.
Any other `connector_type` is `422`.

`MVNE_PLATFORM` is a mobile enablement platform (SIM activation, porting, mobile
usage — Nexus, Transatel). `FIXED_BROADBAND` (schema 27) is a fixed-access
wholesale platform such as BT Wholesale: availability, ordering, appointing,
fault and cease for fixed broadband lines. One connector per provider platform;
its operations are registered in the capability matrix, not as separate types.

**Callable auth types.** `API_KEY`, `HMAC`, `JWT_PASSWORD_GRANT` and
`OAUTH2_CLIENT_CREDENTIALS` are callable. `MTLS` can be registered and given
credentials, but every invoke on such a connector is refused
(`ErrUnsupportedAuth`) until the per-connector TLS client is implemented.

**`OAUTH2_CLIENT_CREDENTIALS`** (RFC 6749 §4.4). The credential holds
`client_id`, `client_secret`, `token_url` and optional `scope`. Before each token
request the gateway checks that `token_url` is an absolute `https` URL, carries
no embedded credentials, and is on the **same host as the connector's
`base_url`** (the port may differ); otherwise the secret is not sent and the call
is rejected as a login failure. The request is `POST token_url` with HTTP Basic
client authentication and `grant_type=client_credentials` (+ `scope`) in a form
body; redirects are not followed. The id and secret are form-encoded before Basic
(RFC 6749 §2.3.1); after a `401 invalid_client`, and only when that encoding
changed them, the request is repeated once with them exactly as typed, because
some providers (Transatel) compare them unencoded. The response must carry `access_token` and,
when present, `token_type: Bearer`; `expires_in` is honoured (5 minutes assumed
when absent, capped at 24 hours). Tokens are cached per tenant, connector and
environment, shared by concurrent calls, renewed `OAUTH2_TOKEN_REFRESH_MARGIN_MS`
(default `300000`, never more than half the token's lifetime) before expiry, and
renewed once after a provider `401` (only the token that call carried is
dropped, so a late `401` never discards a token another call has just renewed —
the same now holds for `JWT_PASSWORD_GRANT`). The credential's Vault path must be
the one derived for the connector, as for `JWT_PASSWORD_GRANT`, and tokens are
only ever issued from the production credential path; the sandbox credential is
never used to obtain one. The connector's `base_url` must be `https`, because the
bearer token travels to it; plain `http` is accepted only to a literal loopback
address (`127.0.0.0/8`, `::1`) for a local mock provider, which the production
egress guard refuses to dial anyway. Otherwise the call is refused before a token
is requested (`409 CONNECTOR_NOT_INVOCABLE`).

**Tenant.** The connector is created in the authenticated tenant. Platform staff
choose a tenant with the `X-Tenant-ID` header (honoured for platform admins only).
A `tenant_id` in the body is accepted only if it equals that tenant, else
`403 TENANT_MISMATCH`. `brand_id` names a brand under the tenant, or is omitted
for a tenant-wide connector; a malformed one is `422`.

**Credential path is never caller-supplied.** `vault_credential_path` in the body
is ignored; the connector points at its derived Vault path once a credential is
submitted (`POST /v1/connectors/{id}/credentials`). A `JWT_PASSWORD_GRANT`
`login_url` must be an absolute `https` URL — the password is posted to it.

**Topology is declared, never defaulted.** `tenancy_mode`, `contracting_entity`,
`credential_scope`, `funds_flow_mode`, `merchant_or_payee_role`, `regulated_role`,
`data_processing_role`, `revenue_presentation` and `arrangement_version` may be
omitted at registration (the connector is DRAFT), but production activation
answers `ACTIVATION_NOT_READY` until all of them are declared. The server never
fills them in.

`uat_mode` ∈ `PROVIDER_SANDBOX` (default) or `PRODUCTION_TEST_SUBSCRIBERS` — set
`PRODUCTION_TEST_SUBSCRIBERS` for a provider with no sandbox, such as MVNOC Nexus
(see "Onboarding, UAT and guardrails" below). Responses also carry `scope_type`,
`uat_mode`, `api_version`, `timeout_ms`, `rate_limit_per_minute`, `certified_at`
and `certified_by`, plus `suspended_from` while `SUSPENDED`; `tenant_id`/`brand_id` are deliberately not returned (ZN-ADR-018).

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
| `POST /v1/operations/{id}/certify` | `integration:connector:certify` | `{status, evidence_note?}` | `200 {operation}` · `422 TEST_EVIDENCE_REQUIRED` for `SANDBOX_PASSED` with no successful call on record and no note |
| `PUT /v1/operations/{id}/completion-deadline` | `integration:connector:write` | `{completion_deadline_seconds}` (positive integer, or `null` to clear; the field is required) | `200 {operation}` |
| `DELETE /v1/operations/{id}` | `integration:connector:write` | — | `204` |

`completion_deadline_seconds` is how long an invocation the provider accepted for
later completion (`PENDING`, e.g. Nexus `100 INPROGRESS`) may wait for its final
callback. Past it, reconciliation reports the invocation as a P1
`UNRESOLVED_OUTCOME`. Set it from the provider's stated completion time for that
operation, never a guess; `null` (the default) means none is stated, nothing is
reported, and the Nexus readiness report lists the write under G6. Every
operation response carries the field, `null` when unset. Each change is evented
(`ConnectorOperationCompletionDeadlineSet`, with who set it).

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

### Canonical provider contract — the route you should use

ED-2026-08 §6 (D-4). You send canonical JSON and never name a provider, a URL or a
provider field, so the supplier behind a capability can be swapped without any
change on your side.

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `POST /v1/providers/payments/authorize` | `integration:provider:invoke` | `{idempotency_key, amount{amount_minor_units,currency_code}, payment_method_token, capture, reference?, description?, customer_ref?, metadata?}` | `200 {status, provider_reference, amount, ...}` |
| `POST /v1/providers/tax/calculate` | `integration:provider:invoke` | `{jurisdiction, transaction_type, line_items[{sku, amount}]}` | `200 {total_tax, line_items, rule_version}` |
| `POST /v1/providers/provisioning/subscribers/lookup` | `integration:provider:invoke` | `{subscriber{msisdn?, iccid?}}` (one required). **No** `Idempotency-Key`: read-only | `200 {response{subscriber{msisdn_last4, iccid_last4}, state, plan_reference?, features?, device?}, provider, contract_version, invocation_id, uat?}` |
| `POST /v1/providers/provisioning/subscribers/usage` | `integration:provider:invoke` | `{subscriber{msisdn, iccid}}` (Nexus needs both). **No** `Idempotency-Key`: read-only; UAT confined to test subscribers | `200 {response{subscriber{msisdn_last4, iccid_last4}, buckets[{category: DATA|VOICE|SMS, scope: HOME|HOME_AND_DOMESTIC_ROAMING|INTERNATIONAL_ROAMING|UNMAPPED, limit, used, remaining: {amount (exact decimal string), unit}, blocked, auto_renew, expires_at?, provider_reference}], read_at}, provider, contract_version, invocation_id, uat?}`. Amounts stay in the provider's unit; an unknown scope or unit is `UNMAPPED`, never guessed |
| `POST /v1/providers/provisioning/sims/activate` | `integration:provider:invoke` | `{idempotency_key, subscriber{iccid}, plan_reference, billing_reference?, postal_code?, emergency_address?, expected_provider_plan?, expected_provider_billing_code?}` (the two expected codes together or not at all; issue #230). **Requires** `Idempotency-Key` (header; also the body key if that is empty) | `202 {response{subscriber{iccid_last4}, state: "PENDING", confirmed: false, provider_reference?}, provider, contract_version, invocation_id, uat?, replayed?}` |
| `GET /v1/providers/provisioning/sims/activation-readiness` | `integration:provider:invoke` | none. Read-only: no provider call, no invocation, no Idempotency-Key, no credential value read (issue #230 deployment gate) | `200 {ready, connector: OK\|NO_CONNECTOR\|AMBIGUOUS_CONNECTOR\|CONNECTOR_ERROR, adapter: OK\|NO_ADAPTER\|NOT_CHECKED, activation: SUPPORTED\|BILLING_CODE_UNVERIFIABLE\|ACTIVATION_UNSUPPORTED\|CODE_VERIFICATION_UNSUPPORTED\|CODE_VERIFICATION_UNDECLARED\|NOT_CHECKED, credential_store{backend, token, permission, secret: {status, reason}}, provider, contract_version}`; a not-ready answer is still `200` |
| `POST /v1/providers/provisioning/sims/activation-mapping/validate` | `integration:provider:invoke` | `{plan_reference, billing_reference, expected_provider_plan, expected_provider_billing_code}` (all required; unknown fields refused). **No** `Idempotency-Key`: read-only, nothing claimed or sent (issue #230) | `200 {result: MATCH\|MISMATCH\|UNMAPPED\|BILLING_UNVERIFIABLE, mismatched_fields[plan\|billing_code], provider, contract_version}` |
| `POST /v1/providers/provisioning/sims/activation-status` | `integration:provider:invoke` | `{idempotency_key, subscriber{iccid}}`. Read-only, no `Idempotency-Key` | `200 {status, confirmed_by?, msisdn?, subscriber_state?, provider_transaction_id?, provider_result_code?, invocation_id?, uat?, detail?}` |
| `POST /v1/providers/provisioning/esims/code` | `integration:provider:invoke` | `{iccid}`. Read-only | `200 {response{media_type, image_base64}}`, `no-store`: the code a phone scans to install the eSIM. Whoever has it can take the line, so it is never logged or kept |
| `POST /v1/providers/provisioning/subscribers/change` | `integration:provider:invoke` | `{change: SUSPEND|RESTORE|TERMINATE|CHANGE_SIM|CHANGE_PLAN|CHANGE_NUMBER, subscriber{msisdn, iccid}, new_iccid?, plan_reference?, postal_code? (CHANGE_NUMBER), reason, idempotency_key}`. **Requires** `Idempotency-Key`. Sent at most once per key, after the line's locks were asked for | `202`, as for an activation: accepted, never done |
| `POST /v1/providers/provisioning/subscribers/change-status` | `integration:provider:invoke` | The same body without `reason`. Read-only | `200` as `activation-status`. `CONFIRMED` only when a subscriber read shows the change on the expected SIM. For CHANGE_NUMBER the answer also gives the new `msisdn`; the old number is given up, so the line's account lock is asked for as for a cancellation. After a refusal before sending it reads `NOT_SENT`; the reason is only in the answer to `change` |
| `POST /v1/providers/provisioning/devices/lookup` | `integration:provider:invoke` | `{imei?, tac?}` (one required). **No** `Idempotency-Key`: read-only | `200 {response{imei_last4, tac, manufacturer, model, network_compatible, volte_capable, wifi_calling_capable, esim_capable, five_g_capable}, ...}` |
| `POST /v1/providers/broadband/addresses/search` | `integration:provider:invoke` | `{postcode, fuzzy_match?, include_technology_markers?}` (`postcode` required). **No** `Idempotency-Key`: read-only | `200 {response{candidates[{openreach_address{nad_id, district_code?, uprn?}, address{building_number?, building_name?, sub_building?, street_name?, sub_street?, locality?, sub_locality?, post_town?, county?, po_box?, postcode, country_code?}, premises_type?, exchange_group_code?, technology_markers?}]}, provider, provider_api_version, contract_version, invocation_id, attempts, duration_ms}`. No match is `candidates: []`. `district_code` may be empty (BT's sample has none); such a candidate cannot currently be used for line availability |
| `POST /v1/providers/broadband/lines/availability` | `integration:provider:invoke` | `{openreach_address{nad_id, district_code, uprn?}}` (`nad_id` required, without whitespace; `district_code` required, letters only; `uprn` 1–12 digits). **No** `Idempotency-Key`: read-only | `200 {response{openreach_address, technologies[{technology: FTTP|SOGEA|FTTC|SOADSL|ADSL|UNKNOWN, available: YES|NO|UNKNOWN}]}, provider, provider_api_version, contract_version, invocation_id, attempts, duration_ms}` |

```bash
curl -X POST "$BASE/v1/providers/payments/authorize" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -d '{"idempotency_key":"'"$(uuidgen)"'",
       "amount":{"amount_minor_units":4999,"currency_code":"GBP"},
       "payment_method_token":"pm_1PfakeCardVisa",
       "capture":false,
       "reference":"ord_7c1f"}'
```

Nothing in that request says "Stripe". ZoikoNex resolves the tenant's active
`PAYMENT_GATEWAY` connector, translates through that provider's adapter, resolves
the credential from Vault, and translates the reply back.

**A `200` is not proof of payment.** Read `status`: `AUTHORIZED`, `CAPTURED`,
`PENDING` or `REQUIRES_ACTION` (follow `next_action_url` for 3-D Secure).

Failures carry a canonical `code`, and `retryable` is derived from that code — so
you never branch on a provider's error string:

| `code` | HTTP | Retryable | What it means |
|---|---|---|---|
| `DECLINED` | `402` | no | The provider refused on the merits. Never retry. |
| `INVALID_REQUEST` | `400` | no | Your canonical request was malformed. |
| `DUPLICATE_REQUEST` | `409` | no | A replay was recognised; the original took effect. |
| `RATE_LIMITED` | `429` | yes | The provider throttled us. |
| `AUTHENTICATION_FAILED` | `502` | no | *Our* credential was rejected — not yours. Operator action. |
| `PROVIDER_UNAVAILABLE` | `502` | yes | The provider failed on a read, or nothing was sent: the connection was refused, the circuit breaker is open, or the call was refused before dispatch. For a Nexus, Transatel or BT Wholesale write it never means "may have been applied": that is `OUTCOME_UNKNOWN`. Payments are unchanged: a Stripe authorization that times out is still reported here. |
| `OUTCOME_UNKNOWN` | `502` (SIM activation `409`) | no | A write **may have reached the provider** and its effect is unknown: the connection failed after it was sent (a timeout, a reset, an answer cut off part-way), the provider answered a write with a 5xx or an unreadable 2xx, or an earlier request with the same `Idempotency-Key` is still running or was interrupted. **Never repeat it under a new key**: that can apply it twice. Read the provider's state (SIM activation: the activation-status route), or repeat with the same key, which never sends it again. |
| `UNMAPPED_PROVIDER_ERROR` | `502` | no | The adapter could not classify the reply. Raise it with us. |
| `UNSUPPORTED_OPERATION` | `501` | no | No canonical adapter for the active connector's provider. |

`AUTHENTICATION_FAILED` is deliberately **not** `401`: your own auth was fine, so
re-authenticating cannot help.

#### Provisioning reads (MVNE — Nexus, Transatel)

Read-only lookups against the tenant's `MVNE_PLATFORM` connection. The one
provisioning write is SIM activation (below); suspension and restore are not
exposed.

Adapters: Nexus (MVNOC / T-Mobile, RUNBOOK §8) and Transatel (Zoiko Mobile UK,
RUNBOOK §9). Transatel's paths come from its public spec (RUNBOOK §9.1); the ZM UK
connection has its API login and two test SIMs and is in test mode (2026-12-17).
It authenticates with `OAUTH2_CLIENT_CREDENTIALS` — see the auth-type note above.

```bash
curl -X POST "$BASE/v1/providers/provisioning/subscribers/lookup" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"subscriber":{"msisdn":"12065550100"}}'
```

- **`state` is never `ACTIVE` by default.** Each adapter translates the statuses
  its provider is known to return (Nexus: `ACTIVE`, `SUSPEND`, `DEACTIVATED`;
  Transatel: its nine documented values). Any other value is `UNKNOWN` unless the
  connection has a registered STATUS mapping for it — see RUNBOOK §8.7.
- **Identifiers come back as last four digits** (`msisdn_last4`, `iccid_last4`,
  `imei_last4`). You already hold the full values you asked about.
- Body, not URL: subscriber identifiers never appear in a path or query string.
- **UAT:** while the connection is in UAT on production, subscriber lookups work
  only for registered test subscribers (others → `400 INVALID_REQUEST`, nothing
  sent), and device lookups are refused (`501`).
- The provider's answer is classified by the connection's result-code registry.
  Status codes differ from payments where the meaning differs:

| `code` | HTTP (provisioning) | Retryable | Meaning |
|---|---|---|---|
| `DECLINED` | `422` | no | The provider refused (e.g. Nexus 105 "subscriber is not valid"). |
| `RESOURCE_NOT_FOUND` | `404` | no | The registry classified the answer as not found. |
| `INVALID_REQUEST` | `400` | no | Malformed, or refused by the UAT test-subscriber guardrail. |
| `RATE_LIMITED` | `429` | yes | Provider quota or the connection's rate policy. |
| `UNSUPPORTED_OPERATION` | `501` | no | No/ambiguous connection, operation not seeded/certified, or device lookup in UAT. |
| `PROVIDER_UNAVAILABLE` | `502` | yes | Provider fault or timeout. |
| `UNMAPPED_PROVIDER_ERROR` | `502` | no | The registry does not classify the answer, a read answered "pending", or a bare HTTP 4xx arrived with no result code (meaning undefined by the provider contract). |
| `AUTHENTICATION_FAILED` | `502` | no | Our credential for the provider was rejected. |

#### SIM activation (provisioning.sim.activate)

The single canonical provisioning write, used by order-management-provisioning
for retail orders (Zoiko Mobile USA, DriverX Mobile). Retail websites never call
it: they call OMP `POST /v1/order-activations`.

- **Plan and billing codes come from the connection's registered mappings.**
  `plan_reference` and `billing_reference` are canonical; a value with no
  registered mapping is `400 INVALID_REQUEST` and nothing is sent.
- **`DXT0001` and `DXT0002` are never sent** (issue #226). They are internal
  SKUs of the DriverX Voice Boost add-ons, not plan or billing references. As
  `plan_reference` or `billing_reference` (any case) they are refused with
  `400 INVALID_REQUEST` before any mapping lookup or dispatch.
- **Expected provider codes (issue #230).** A caller that has verified the
  provider codes elsewhere (OMP, from Product Catalogue) sends them as
  `expected_provider_plan` and `expected_provider_billing_code`. The adapter
  compares them with the values it resolves for `plan_reference` and
  `billing_reference`, inside its build, **before any Idempotency-Key is claimed
  or anything is sent**. A difference is `400 INVALID_REQUEST` with
  `details.reason: PROVIDER_CODE_MISMATCH` (the message names the field, never a
  code value). The codes are not part of the idempotency fingerprint. An
  adapter that cannot resolve without sending refuses expected codes with
  `501 UNSUPPORTED_OPERATION`.
- **Transatel fails closed.** Its billing values (activation profile, rate plan)
  are connector-wide, not per product, so an expected billing code can never be
  verified: an activation carrying expected codes is refused with
  `details.reason: BILLING_CODE_UNVERIFIABLE`, and the validate route answers
  `BILLING_UNVERIFIABLE`, until a product-specific billing mapping exists.
- **`activation-mapping/validate`** runs the same resolution and comparison
  without building, claiming, recording or sending anything. A reference with
  no registered mapping is `UNMAPPED`. `DXT0001`/`DXT0002` as a reference or
  expected code are `400 INVALID_REQUEST`. `details.reason` is the one stable
  field under `details`; branch on it, never on `provider_code` or
  `provider_message`.
- **`activation-readiness`** answers, for the caller's tenant, whether a SIM
  activation could be sent and verified, without sending, recording or reading
  any credential value. It resolves the connector, classifies a missing or
  ambiguous connector or a repository error separately (`connector`), checks
  that the adapter is registered (`adapter`), and reports its declared code
  verification (`activation`; Nexus `SUPPORTED`, Transatel
  `BILLING_CODE_UNVERIFIABLE`). For the connector's credential path it checks
  the credential store (`credential_store`): for Vault, `auth/token/lookup-self`
  (valid, not expiring within 10 minutes), `sys/capabilities-self` (read
  permitted on the KV v2 data path), and the secret's **metadata** only
  (exists; current version not deleted or destroyed). The secret's data is
  never requested. No path, token or version is reported, and the log line
  carries statuses only. With development credentials the backend is `dev`
  and never ready. A shape check of the secret's fields is not performed (it
  needs Security approval). `ready` is true only when everything is `OK` and
  `activation` is `SUPPORTED`. Order Management's `server preflight` calls it
  per brand before a release is activated (its `API.INTEGRATION.md` §6.5.1).
- **Sent at most once per `Idempotency-Key`** (Stage 1 claim). A repeat with
  the same key never reaches the provider: it answers `202` with
  `replayed: true`. The key is separate from the MVNO-C `partnerTransactionId`,
  which the adapter generates.
- **`202` is acceptance, never activation.** `confirmed` is always `false`
  here. Ask `activation-status`:

| `status` | Meaning |
|---|---|
| `NOT_SENT` | No claim exists for this key on any of the tenant's connections: nothing was sent. Safe to send. A write sent through a connection that has since been replaced reads `OUTCOME_UNKNOWN`, never `NOT_SENT`. |
| `IN_PROGRESS` | The send is in flight (claim younger than 15 minutes). |
| `PENDING` | The provider accepted; no authoritative evidence yet. |
| `OUTCOME_UNKNOWN` | The send's result cannot be known (stale claim, lost answer). **Never re-send**: keep reading. |
| `REJECTED` | The provider refused (final callback or result code). |
| `CONFIRMED` | Authoritative evidence: an authenticated, deduplicated provider notification **of an activation type** (MVNO-C `ActivateSubscriber`) that completed this invocation as final SUCCESS (matched by tenant, connector and provider transaction id) and whose ICCID HMAC matches, or a subscriber lookup by ICCID reading `ACTIVE` for that ICCID. A notification of another type, another SIM or not final is ignored in favour of the lookup. `confirmed_by` is `PROVIDER_CALLBACK` or `SUBSCRIBER_LOOKUP`; `msisdn` is returned in full only here. |

- **UAT:** on a connection in UAT on production, activation is allowed only for
  registered test subscribers (others → `400 INVALID_REQUEST`, nothing sent).
  **Production** needs an ACTIVE connection and the operation CERTIFIED
  (`REQUIRE_CONNECTOR_CERTIFICATION`, on by default); otherwise `501`.
- Specification: [`internal/delivery/http/openapi.yaml`](internal/delivery/http/openapi.yaml)
  (served at `/swagger/openapi.yaml`).
- Errors: as the provisioning reads above, plus `409 OUTCOME_UNKNOWN`
  (`retryable: false`): the activation may have reached the provider (a timeout
  or dropped connection after sending, or an earlier request with the same key
  still running or interrupted). Read the activation status; never repeat the
  write under a new key. `PROVIDER_UNAVAILABLE` on an activation means nothing
  was sent.

#### Fixed broadband (FIXED_BROADBAND — issue #69)

The canonical contract for fixed-access wholesale broadband
(`internal/domain/providercontract/broadband.go`) is served by the **BT Wholesale
adapter** (`internal/adapter/btwholesale`, `provider_name` `bt-wholesale`). The
gateway exposes it in-process as `providergateway.Broadband`. **Only the two reads
have a northbound HTTP route**, and no inbound BT callback route exists.

| Route | Operation |
|---|---|
| `POST /v1/providers/broadband/addresses/search` | `broadband.address.search` |
| `POST /v1/providers/broadband/lines/availability` | `broadband.line.availability` |

Both require `integration:provider:invoke` and take no `Idempotency-Key`. The
handler reads at most the first 1 MiB of the body and decodes the first JSON value
in it; JSON cut off at that limit is `400 INVALID_INPUT`. POST so postcodes and
Openreach keys never appear in a URL. The tenant and brand come only from the
token; the request has no tenant, brand or connector field, and any such field in
the body is ignored. The gateway
resolves the tenant's single ACTIVE `FIXED_BROADBAND` connector for the brand;
none or more than one is `501`. Errors use the canonical mapping (`400`
`INVALID_REQUEST`, `429`, `501`, `502`), except that `RESOURCE_NOT_FOUND` is
`404`. A gateway that is not configured, or does not serve broadband, is `503
GATEWAY_NOT_CONFIGURED`. Responses carry postal addresses and NAD/UPRN keys:
treat them as personal data. The handlers log no request or response body.

**Not routed:** appointment search (the supplier has not confirmed it holds no
slot), offering qualification, address registration, appointment booking and
order submission. There is no order-status, service-test or callback route.

**District code.** Line availability requires `openreach_address.district_code`
(letters only). Address search returns it only when BT sends one, and BT's
address-search sample has none, so a candidate's `district_code` may be empty. A
candidate without a valid district code cannot currently be used for line
availability (`400 INVALID_REQUEST`).

| Operation | BT API (April 2026 DOCX) | Side effect | `idempotency_key` | Auto-retry | Gateway in `cmd/server` |
|---|---|---|---|---|---|
| `broadband.address.search` | 2 · `GET /common/geographicAddressManagement/v1/geographicAddress` | none (read) | not used | yes | dispatched |
| `broadband.line.availability` | 3 · `GET /v1/line-availability/line` | none (read) | not used | yes | dispatched |
| `broadband.appointment.search` | 6 · `POST /common/appointmentManagement/v4/searchTimeSlot` | none presumed, **unconfirmed** | not used | **no** | dispatched, one attempt |
| `broadband.offering.qualify` | 5 · `POST /hubco/tmf/productOfferingQualification/v4/productOfferingQualification` | **unconfirmed** | optional | no | **refused always** (`501`) |
| `broadband.address.register` | 4 · `POST /common/geographicAddressManagement/v1/geographicAddress` | write | **required** | no | refused (`501`): writes not enabled |
| `broadband.appointment.book` | 7 · `POST /common/appointmentManagement/v4/appointment` | write | **required** | no | refused (`501`): writes not enabled |
| `broadband.order.submit` | 9 · `POST /hubco/tmf/productOrderingManagement/v4/productOrder` | write | **required** | no | refused (`501`): writes not enabled, and needs a contact resolver |

API 1 (token) is the OAuth2 exchange, not an operation. API 8 is BT's inbound
notification. API 10 is a second example of API 4, not a separate operation. Order
status and service test are **not implemented**: no document describes them.

- **Classification is by effect, not HTTP verb.** Appointment search is a POST
  that BT has not confirmed is side-effect-free, so it is dispatched like a read
  but attempted once and never dead-lettered. Qualification's effect is
  undocumented, so it is refused by the gateway in every configuration until BT
  confirms it. The adapter still builds and parses it, and both are tested.
- **Writes are an explicit opt-in.** The gateway dispatches the three writes only
  when built `WithBroadbandWrites(resolver)` with a non-nil resolver
  (`WithBroadbandWrites(nil)` enables nothing). `cmd/server` does not enable them.
  Writes and qualification are refused on `POST /v1/connectors/{id}/invoke` with
  `403 CANONICAL_GATEWAY_ONLY`, whatever their certification and whether or not
  `REQUIRE_CONNECTOR_CERTIFICATION` is on, on every `FIXED_BROADBAND` connector
  whatever its `provider_name`; only rows matching a catalogue read exactly (name,
  method and path) remain callable there. A write
  is also refused, with nothing sent, if the invocation gateway has no idempotency
  key store.
  Every write needs an `idempotency_key` (validated before dispatch) and is attempted
  once. The BT interpreter reports every operation except the two reads as
  effectful, so that holds **even if the capability-matrix row says
  `is_retryable: true`**. A 5xx, timeout or unreadable 2xx on a write is
  `OUTCOME_UNKNOWN`: reconcile with BT before repeating it (INT-API-016).
- **Two address references, never interchangeable.**
  `openreach_address {nad_id, district_code, uprn?}` is the Openreach NAD key that
  identifies the line. Availability, qualification and appointing use it.
  `site_address {site_address_id}` is the site record that
  `broadband.address.register` returns. An order carries **both**. BT receives them
  as `place[]` with roles `SiteAddress` and `OpenreachAddress` (the latter with
  `districtCode`). A missing or whitespace-containing identifier is
  `400 INVALID_REQUEST`.
- **Identifier prefixes are advisory.** BT's samples show NADs starting `A` and
  site ids starting `R`, but BT has not confirmed either format. An identifier with
  a different prefix is **accepted**. `PrefixAdvisory` exposes the check for review
  only.
- **No supplier account data in a request.** CUG, reseller and billing-account
  ids, and BT product codes, come from the connector's registered mappings (below).
  Products travel as canonical references, and billing as a canonical
  `billing_reference`.
- **Speeds are integer kbps.** Availability is `YES`/`NO`/`UNKNOWN`, never a bare
  boolean. A BT state the document does not show (anything but `done`, `approved`,
  `confirmed`, `acknowledged`) reads as `UNKNOWN`, never as success.
- **Qualification answers (API 5) come in two documented shapes, and both are
  read.** The DOCX answer gives a qualification `id` and `state` (`done` →
  `COMPLETE`) and per item a `state` (`approved` → availability `YES`) and
  `eligibilityUnavailabilityReason` codes. The HTML answer gives per item
  `product.productCharacteristic` entries: `AccessTechnology` (`FTTP`, `SOGEA`,
  `FTTC`, `SOADSL`; anything else, ADSL included, is `UNKNOWN`),
  `productAdvertisedDownloadSpeed` / `productAdvertisedUploadSpeed` (Mbit/s) and
  `AVAILABILITY_FLAG` (`Y` → `YES`, `N` → `NO`, anything else `UNKNOWN`). Each
  answer item is one offering, the requested family's or an alternative, in BT's
  order; BT's item ids are not read. Where an item gives both a `state` and a
  flag, each must be definite and they must agree, or availability is `UNKNOWN`;
  a characteristic given twice with different values is unknown. Speeds are
  converted from decimal Mbit/s to integer kbps by shifting digits, with no
  floating point: `0.5` is `500`. A speed that is not a plain decimal, or not a
  whole number of kbps (`0.0625`), is not reported (`0`, "not stated"), never
  rounded. **`product_offering_ref` is always empty in a qualification answer:**
  no registered mapping translates BT's returned offering ids (the HTML shows
  ids such as `SOGEA 0.5_0.5M`) back to canonical references, and `PLAN` maps
  the other way, to order offering ids and qualification families, so it is not
  reversed. Qualification remains refused by the gateway.
- A `FIXED_BROADBAND` connection is resolved only when `ACTIVE`. UAT on production
  is an MVNE arrangement; the BT interpreter refuses every BT operation in that mode.

**Appointments (APIs 6 and 7).**

- `AccessTechnology` follows the HTML flow document's mapping. SOGEA is the only
  technology whose value depends on `line_type`:

  | Canonical | `line_type` NEW | `line_type` EXISTING |
  |---|---|---|
  | `FTTP` | `FTTP` | `FTTP` |
  | `SOGEA` | `SOGEA New Line` | `SOGEA Existing Line` |
  | `FTTC` | `FTTC` | `FTTC` |
  | `SOADSL` | `SOADSL` | `SOADSL` |
  | `ADSL` | `ADSL` | `ADSL` |

  ADSL is not in the HTML list; it is sent as the DOCX API 6 example shows. The two
  documents conflict on it. Order submission (API 9) still sends the canonical
  name as `ATT_RT_AccessTechnology`; the mapping is applied to appointments only.
- `line_type` reaches BT only through that mapping (and through
  `ATT_RT_InstallType` on the order). `product_offering_ref` is **ignored** for
  appointments: the product specification always comes from the
  `bt.appointment_product_specification` mapping.
- A booking is made by its window: both API 7 examples send `validFor` only, not
  the slot `id` that API 6 returns. No address is sent, because the DOCX and HTML
  API 7 examples structure it differently.
- `directory_number` is sent when given and is **not required**. The DOCX requires
  it for FTTC migrations, but a request cannot tell a migration from another
  existing-line booking.
- A booking is `CONFIRMED` only when BT says `confirmed` in `state` (the DOCX
  example) or `status` (the HTML example). If both are present they must both say
  `confirmed`; a disagreement is `UNKNOWN`. Any other value is `UNKNOWN`.
- A 2xx booking without a readable `validFor` window (missing, unparsable, or
  end not after start) is `OUTCOME_UNKNOWN`, whatever its state: BT may hold an
  engineer, so it is never retried and must be reconciled first. No appointment
  lookup or cancel API is documented, so reconciliation is manual.
- API 6 sends `earliest_start` with milliseconds; API 7 sends whole seconds. The
  DOCX and HTML API 6 examples differ in precision.

**BT request headers.** The adapter and the invocation gateway add these. A
canonical caller cannot set or override them.

| Header | Where | Source |
|---|---|---|
| `Authorization: Bearer …` | every request | OAuth2 client-credentials token source |
| `APIGW-Tracking-Header` | every HTTP request, retries and the re-send after a token refresh included | a fresh UUID v4 per request (BT `RequestDecorator`) |
| `Accept: application/json` | every request | adapter |
| `Destination-System: XMLGW` | line availability | adapter (fixed, per the DOCX) |
| `target: Enterprise-ROBT` | address registration | adapter (fixed, per the DOCX) |
| `productFamily` | appointment search and booking | mapping `bt.appointment_product_family` |
| `apigw-client-id` | order submission only | the connector's Vault credential (`value`) |
| `Content-Type: application/json` | every request with a body | invocation gateway |
| `Idempotency-Key` | address registration, appointment booking, order submission, and qualification when a key is given | invocation gateway: the canonical `idempotency_key`. **Not in BT's documents**; whether BT honours, ignores or rejects it is unconfirmed |
| `X-Correlation-ID` | every request that has a correlation id | invocation gateway. **Not in BT's documents** |

The tracking header is generated per request in the invocation layer, not by the
adapter. Adapter headers are part of the idempotency fingerprint, so a random
value there would make every retry of a key look like a different request.

**Authentication.** The connector is `OAUTH2_CLIENT_CREDENTIALS` and uses the
existing provider-neutral token source unchanged. It sends an RFC 6749 form-body
token request (`grant_type=client_credentials`, HTTP Basic client authentication)
and reads a snake_case response (`access_token`, `token_type`, `expires_in`), as
the April 2026 DOCX documents. **Discrepancy for BT to confirm:** the supplementary
HTML shows a camelCase response (`accessToken`, `tokenType`, `expiresIn`). It is
not accommodated. If BT answers in camelCase, the token request fails closed
(`ErrInvalidTokenResponse`) and no call is made.

**Configuring a BT connector.**

1. Register a `FIXED_BROADBAND` connector with `provider_name` `bt-wholesale`,
   `auth_type` `OAUTH2_CLIENT_CREDENTIALS` and an `https` `base_url` (BT's API
   host). The token URL must be on the same host.
2. Submit the credential through onboarding: `client_id`, `client_secret` and
   `token_url` (BT's `/oauth/accesstoken`). For orders, also `value` = the
   `apigw-client-id` and `header_name` = `apigw-client-id`. Without it, an order is
   refused before anything is sent (`501`, "lacks configuration"). Reads do not need
   it. No credential value is in code, configuration files or these docs.
3. Seed the capability matrix: `POST /v1/connectors/{id}/operations/seed`
   registers the seven operations above, all `UNCERTIFIED`. Only address search and
   line availability are seeded `is_retryable`.
4. Register the connector's mappings (INT-ARC-012, maker-checker). An unmapped
   value refuses the call before dispatch. Nothing has a default.

| Mapping kind | Canonical value | BT value |
|---|---|---|
| `PLAN` | `product_offering_ref` | product offering id (order) |
| `PLAN` | `product_family_ref` | offering family (qualification) |
| `FEATURE` | each of `add_on_offering_refs` | add-on offering id (order sub-items) |
| `BILLING_CODE` | `billing_reference` | billing account id |
| `BILLING_CODE` | `bt.cug_id` | CUG id (`relatedParty` role `BtCug`) |
| `BILLING_CODE` | `bt.reseller_id` | `ATT_RT_ResellerID` |
| `BILLING_CODE` | `bt.appointment_product_family` | `productFamily` header |
| `BILLING_CODE` | `bt.appointment_product_specification` | `productSpecification.id` |
| `BILLING_CODE` | `bt.install_type.new` / `bt.install_type.existing` | `ATT_RT_InstallType` for `line_type` |

The `bt.` canonical values are reserved for connector settings. A
`billing_reference` starting `bt.` is refused, so a caller cannot ask for the CUG by
naming it.

**Errors and PII.** A BT error body may echo what it was sent, and an order carries
the site contact. So no BT prose is kept anywhere. The BT interpreter classifies
answers by HTTP status. The ledger's `error_summary` and a DLQ `failure_reason`
read `<code> BT Wholesale answered HTTP <status>`, where `<code>` is BT's `subCode`
or `code` only if it is a short token (letters, digits, `.` `_` `:` `-`, at most 32
characters). The canonical error carries the same code as `provider_code` and
never a `provider_message`. No BT error code is given a meaning: they are recorded,
not interpreted.

| BT answer | Read | Write (or appointment search, qualification) |
|---|---|---|
| 401 / 403 | `AUTHENTICATION_FAILED` | `AUTHENTICATION_FAILED` |
| 429 | `RATE_LIMITED` (retried) | `RATE_LIMITED` (not retried) |
| 400 / 409 / 422 | `INVALID_REQUEST` | `DECLINED`: nothing applied |
| 404 with a code / bare | `RESOURCE_NOT_FOUND` / `UNMAPPED_PROVIDER_ERROR` | same |
| 408 / 5xx | `PROVIDER_UNAVAILABLE` (retried) | `OUTCOME_UNKNOWN` (not retried) |
| No answer: timeout, reset or an answer cut off after sending | `PROVIDER_UNAVAILABLE` (retried) | `OUTCOME_UNKNOWN` (not retried); a 4xx whose body was cut off is still read by its status |
| Connection refused: nothing sent | `PROVIDER_UNAVAILABLE` (retried) | `PROVIDER_UNAVAILABLE` |
| 1xx / 3xx | `PROVIDER_UNAVAILABLE` | `OUTCOME_UNKNOWN` |
| 2xx that cannot be read | `UNMAPPED_PROVIDER_ERROR` | write: `OUTCOME_UNKNOWN`; appointment search and qualification: `UNMAPPED_PROVIDER_ERROR` |

A qualification answer is unreadable only when it is not a JSON object of the
documented shape (for example an item `state` that is not text). A malformed
product or characteristic inside a readable answer leaves that offering's values
`UNKNOWN` or not stated instead.

**Site contact resolution.** BT's order needs a primary site contact with a
**given name, family name and email address**. The canonical order carries only
`customer_contact_ref`.

1. **Upstream resolution.** `providercontract.SiteContactResolver` resolves the
   reference, within the caller's tenant, before the adapter runs. The gateway
   passes the result to the adapter in-process as an `OrderSubmission`. The adapter
   calls no service. No implementation is wired in `cmd/server`: without one, an
   order is refused before any connector is resolved (`501`).
2. **All three required.** A missing or malformed value refuses the order before
   dispatch (`400`). Nothing is defaulted or filled with a placeholder. A resolver
   error is reported as "could not be resolved", and its text is neither returned
   nor logged.
3. **Memory only.** `SiteContact` formats, logs and marshals as
   `[site contact redacted]`. The values appear only in the body sent to BT.
4. **Never persisted.** Where each record stands:

| Record | What it holds | Contact PII? |
|---|---|---|
| Invocation ledger | `request_bytes` (a count), redacted URL, status-only summary | no |
| Idempotency claim | a SHA-256 fingerprint of the request, and the result without its body | no |
| DLQ | connector, operation, path params, key; writes are never dead-lettered | no |
| `error_summary` / DLQ `failure_reason` | for BT: code token and HTTP status only | no |
| Logs | identifiers and `customer_contact_ref` only | no |
| Canonical errors | fixed adapter text and a code token | no |
| Outbox events | none emitted for broadband yet; must carry `customer_contact_ref` only | n/a |

The idempotency fingerprint covers the body sent to BT, so a retry with the same
key must resolve the same contact values, or it is refused as a reused key.

**Order notifications (API 8).** `btwholesale.ParseNotification` reads BT's
`ProductOrderStateChangeEvent` / `ProductOrderCreationNotification` payload into
identifiers, event time, a canonical order state (`ACKNOWLEDGED` only when BT
says `acknowledged`) and error `subCode`s. BT's message and reason text are dropped.
**It is not wired to any route.** BT's webhook registration, the authentication it
applies to calls it makes to us, and its source addresses are unconfirmed. The
existing Nexus callback endpoint and its behaviour are unchanged.
`btwholesale.CallbackParser` adapts it to the provider callback receiver but is
**not registered** (no `WithProvider` in `cmd/server`): its `Verify` refuses every
notification until BT's authentication is confirmed, and it sets no outcome, so it
would complete no invocation. Its acknowledgement is a placeholder until BT's
documented answer is recorded. Redeliveries would be recognised by body digest only;
`eventId` deduplication waits for BT to confirm its uniqueness. An accepted order
submission records BT's order id (`productOrder.id`) as the ledger row's
`provider_transaction_id`, which is what a notification would be correlated on. It
is recorded only when the request sent was a `BTProductOrder`, BT answered 2xx with
`state` `acknowledged`, and the answer's `externalId` is exactly (after trimming
whitespace) the `order_reference` sent. An answer with a missing or different
`externalId` records nothing and is reported as `OUTCOME_UNKNOWN`, never as
accepted: it may be about another order, and BT may still have placed this one.
An `acknowledged`-less answer with the right reference is reported as not accepted
(`state` `UNKNOWN`) and records nothing either.

Repeating an order submission with the same `idempotency_key` and the same request
sends nothing to BT. It returns the first submission's result, marked replayed,
only when that submission succeeded and recorded BT's order id: `accepted` true,
`state` `ACKNOWLEDGED`, the `order_reference` and BT's order id. BT's
`requestedCompletionDate` is not kept, so a replay omits it. In every other case
(BT refused the order, the outcome was unknown, or the answer was not recorded as
accepted) the repeat returns `OUTCOME_UNKNOWN`; reconcile with BT before placing
the order again under a new key. The same key with a different request is still
refused before anything is sent, as before.

Repeating an address registration (API 4) with the same `idempotency_key` and the
same address likewise sends nothing to BT. It returns the first registration's
`site_address`, marked replayed, only when that registration succeeded (2xx) and
its answer carried a non-empty `id` of at most 64 characters, the id the first call
returned. BT's postal address in that answer is not kept, so a replay returns
`site_address` only. Every other first outcome (refused, 5xx, timeout, no or blank
`id`, an unreadable answer) is `OUTCOME_UNKNOWN` on repeat. The site address id is
kept only in the idempotency key's recorded result (`replay_reference`): it is not
the ledger row's `provider_transaction_id`, is not returned by the raw invoke route,
and is never correlated with an API 8 notification. Its `R` prefix is not checked.

Order body (canonical):

```json
{"idempotency_key":"…","order_reference":"ord_…",
 "product_offering_ref":"…","add_on_offering_refs":["…"],"billing_reference":"…",
 "site_address":{"site_address_id":"R…"},
 "openreach_address":{"nad_id":"A…","district_code":"…","uprn":"…"},
 "appointment":{"appointment_id":"…","start":"2030-01-07T08:00:00Z"},
 "customer_contact_ref":"…","access_technology":"SOGEA","line_type":"NEW",
 "end_user_type":"RESIDENTIAL","contract_term":{"length":12,"unit":"MONTH"},
 "requested_completion_date":"2030-01-07T08:00:00Z"}
```

`access_technology` ∈ `FTTP`, `SOGEA`, `FTTC`, `SOADSL`, `ADSL`.
`line_type` ∈ `NEW`, `EXISTING`. Booking results and submission results carry
`confirmed` / `accepted`. An accepted order is not a live line.

Amounts are integer minor units in both directions (`4999` = 49.99 for a
2-exponent currency; do not assume 2 — JPY is 0, KWD is 3). An adapter may change
the representation a provider requires but never the economic amount, and the
contract tests prove it.

### Outbound invocation — the low-level passthrough

Names a connector and carries a provider-shaped payload, which ties you to one
supplier. §6.2 treats this as the stopgap for capabilities that have no canonical
operation yet — prefer the canonical routes above where one exists.

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `POST /v1/connectors/{id}/invoke` | `integration:connector:invoke` | `{operation, path_params?, query?, headers?, payload?}`; `Idempotency-Key` required | `200` · `202` · `403` · `409` · `422` · `429` · `502` — see the outcome table (`403 CANONICAL_GATEWAY_ONLY`: an operation reserved for the canonical gateway, such as a broadband write); every one carries the invocation once it reached the ledger |
| `GET /v1/invocations` | tenant | `?connector_id&limit` | `200 {invocations}` |
| `POST /v1/connectors/{id}/manual-changes` | `integration:manual-change:write` | `{msisdn?, iccid?, operation, incident_reference, reason, performed_by, performed_at}` | `201` change (OPEN). From then on automated writes naming the line answer `409 MANUAL_CHANGE_OPEN` until it is reconciled (RUNBOOK 8.10) |
| `GET /v1/manual-changes` | tenant | `?status=OPEN\|RECONCILED&limit` | `200 {data[change]}` (lines as last 4 digits) |
| `POST /v1/manual-changes/{id}/reconcile` | `integration:manual-change:write` | `{msisdn?, iccid?}` (the same line) | `200` change RECONCILED with `carrier_state`, `carrier_plan_reference`, `reconcile_invocation_id` / `409` line mismatch, already reconciled, or `PROVIDER_STATE_UNKNOWN` |
| `GET /v1/connectors/{id}/line-alert-settings` | tenant | | `200` settings / `404 LINE_ALERT_SETTINGS_NOT_FOUND` (alerts cannot be sent; readiness G3 is blocked) |
| `PUT /v1/connectors/{id}/line-alert-settings` | `integration:connector:write` | `{service_grade, language, port_out_message, sim_change_message, version}`. Each message must contain `{last4}` and no other placeholder, at most 320 characters. `version` 0 creates, else the current version | `200` settings / `400 INVALID_INPUT` / `409 VERSION_CONFLICT` |
| `GET /v1/connectors/{id}/line-alert-email-settings` | tenant | | `200` email fallback text / `404 LINE_ALERT_EMAIL_SETTINGS_NOT_FOUND` (an undelivered SMS alert is not followed by an email) |
| `PUT /v1/connectors/{id}/line-alert-email-settings` | `integration:connector:write` | `{port_out_subject, port_out_body, sim_change_subject, sim_change_body, version}`. Subjects one line, at most 200 characters; bodies at most 2000 and must contain `{last4}`; no other placeholder. Can be set before the SMS settings. `version` 0 creates, else the current version | `200` settings / `400 INVALID_INPUT` / `409 VERSION_CONFLICT` |
| `GET /v1/line-alerts` | tenant | `?connector_id&limit` (max 200) | `200 {data[alert]}`: `request_type` PORT_OUT or SIM_CHANGE, `decision`, `msisdn_last4`, `status` PENDING, SENDING, SENT, FAILED, UNKNOWN or WITHHELD (the line has a Safe Connections hold: nothing was sent), `invocation_id`, `detail`, `sent_at`, and the email fallback for an undelivered SMS: `fallback_status` SENT, FAILED or NOT_AVAILABLE, `fallback_detail` (address masked), `fallback_at`. Never the full number |
| `GET /v1/connectors/{id}/sftp/files` | `integration:mft:read` | `?path` | `200 {path, entries[{name, size_bytes, modified_at, is_dir}]}` on an `MFT_SFTP` connector. Read-only; pinned host key (RUNBOOK 8.9) |
| `GET /v1/connectors/{id}/sftp/preview` | `integration:mft:read` | `?path&rows` (max 20) | `200 {path, size_bytes, modified_at, sha256, gzipped, text, lines, delimiter, header, sample_rows, complete}`; identifiers, PINs, PUKs and eSIM activation codes masked. `502 HOST_KEY_MISMATCH` / `SFTP_FAILED`, `422 NOT_CONFIGURED` (no login, no pin), `503 CREDENTIAL_STORE_UNAVAILABLE` (Vault cannot be read; the stored login is unaffected, RUNBOOK 7.5) |
| `GET /v1/connectors/{id}/sftp/sim-batch` | `integration:mft:sim-export` | `?path` (a file in `sim_out/`) | `200 {batch, line_report{path, report_date, sha256, lines}, rows, on_carrier_line}`; `batch` is the body for order-management `POST /v1/sim-inventory/batches`. Holds full ICCIDs, never a PIN, PUK or activation code. `400 INVALID_INPUT` / `422 FILE_NOT_USABLE` (unknown columns, no usable line report) (RUNBOOK 8.9) |
| `GET /v1/connectors/{id}/sftp/lines` | `integration:mft:line-export` | | `200 {source_account, line_report{path, report_date, sha256, lines}, lines[{msisdn, iccid, state, billing_code, bundle_id, activation_date, expiration_date}]}`: every line on MVNO-C's newest daily report, in its own values. Holds full numbers and ICCIDs, never an IMSI. `422 FILE_NOT_USABLE` (no usable report) (RUNBOOK 8.9) |
| `GET /v1/sim-change-outcomes` | tenant | `?from&to` (RFC 3339) | `200 {attempts, succeeded, refused_by_protection, failed, pending, by_outcome, invocation_ids}`: carrier outcomes of SIM changes created in the period, final outcome from the provider callback where it completed the call. FCC SIM-change record (#196) |

```bash
curl -X POST "$BASE/v1/connectors/$CONNECTOR_ID/invoke" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Idempotency-Key: $(uuidgen)" \
  -d '{"operation":"calculate_tax","payload":{"jurisdiction":"US-CA","amount":"0.35"}}'
```

Response carries `invocation_id`, `provider`, `status` (the provider's HTTP
status), `outcome`, `attempts`, `duration_ms`, the provider's `response`, and
`dlq_id` when a terminal failure was queued for replay. The credential is
resolved server-side from the connector's vault path and never appears in the
request or the response. `JWT_PASSWORD_GRANT` connectors log in server-side and
reuse the token until it nears expiry; a 401 triggers one re-login.

**`outcome` is the answer, not `status`.** Some providers — Nexus among them —
answer a refused request with HTTP 200 and a result code in the body. For a
connector with a registered interpreter the response is classified against the
connector's result-code registry (below) and also carries:

| Field | Meaning |
|---|---|
| `outcome_class` | `SUCCESS`, `PENDING`, `BUSINESS_REJECTION`, `NOT_FOUND`, `IN_PROGRESS_CONFLICT`, `RATE_LIMITED`, `TRANSIENT`, `PROVIDER_FAULT`, `UNMAPPED`, `AUTH_FAILURE` |
| `provider_code`, `provider_message` | What the provider said, e.g. `GENS-0013 Invalid MSISDN` |
| `action_to_fix` | The provider's own remedy, for display to the operator |
| `requires_escalation` | The provider says to raise a ticket |
| `warning_codes` | Warnings on an otherwise successful answer |
| `provider_transaction_id` | The id we sent (Nexus `partnerTransactionId`); fresh per request, and the key callbacks are matched on |

| `outcome` | HTTP | Meaning |
|---|---|---|
| `SUCCESS` | `200` | Applied |
| `PENDING` | `202` | Accepted, not yet applied; completed by callback or status query. Do not bill against it. |
| `PROVIDER_REJECTED` | `422` · `429` (provider quota) · `409` (subscriber busy) | The provider refused; fix the request (`action_to_fix`), or back off. |
| `OUTCOME_UNKNOWN` | `502` | A write whose effect is unknown. **Query provider state before retrying** — a retried activation can allocate a second number. |
| `PROVIDER_ERROR`, `TIMEOUT`, `TRANSPORT_ERROR` | `502` | The provider failed or did not answer. |
| `REJECTED` with `code` `PROVIDER_SUSPENDED` | `503` | Refused before dispatch: the connector's circuit breaker is open (≥50% of its last 20 calls failed or timed out; it probes again after 60 s, backing off to 15 min) or it is at its in-flight limit. **Nothing was sent**, so retrying later is safe, writes included. A business refusal or a `4xx` never opens the breaker. |

Every non-2xx response also carries the standard error envelope fields (`code`
= the outcome, `message`, `details`, `correlation_id`, `retryable`). Identifiers
the provider echoes into its message are masked in the ledger. A call that
failed in transport (`code` `PROVIDER_UNREACHABLE`, `502`) or was throttled by a
rate policy (`RATE_LIMITED`, `429`, with `Retry-After`) still carries
`invocation_id`, `outcome` and the rest whenever a ledger row was written — an
`OUTCOME_UNKNOWN` here is exactly the case to query before retrying. A UAT call
carries `"uat": true`.

**One provider call per `Idempotency-Key`, whatever the outcome.** The gateway
claims the key (per tenant and connector) before anything is sent:

| Retry with the same key | Answer |
|---|---|
| Same request, first one finished | The first call's recorded result, same status, header `Idempotent-Replay: true`. Nothing is sent and no rate budget is spent. The provider's raw `response` body is not replayed — like the ledger, the claim never stores it. |
| Same request, first one still running | `409 IDEMPOTENCY_IN_PROGRESS` — query its outcome, do not resend. |
| Same request, first one never finished (claimed over 15 minutes ago and never settled: the process stopped mid-call) | `409 IDEMPOTENCY_OUTCOME_UNKNOWN` — the call may have reached the provider. Nothing is resent, and the claim is kept and reported by reconciliation. Read the provider's state (RUNBOOK §8.3) before retrying with a new key. |
| Different operation, parameters, headers or payload | `422 IDEMPOTENCY_KEY_REUSED` |
| First one was refused before anything was sent (connector not invocable, uncertified, not a UAT test subscriber, rate-limited locally…) | Runs normally: the refusal freed the key, so a retry after fixing the cause is not stuck with the old answer. |

This holds across replicas (the claim is a primary key in
`integration.invocation_idempotency_keys`) and covers what the service-wide
idempotency middleware does not: it replays only 2xx answers, so on its own a
retried `OUTCOME_UNKNOWN`, `PENDING`, provider refusal or provider `429` would
have been sent again. A console should keep one key per logical call and reuse
it on retry.

State-changing operations are never retried automatically: Nexus confirmed its
transaction id is not deduplicated, so a repeat is a second write. Whether an
operation is a write comes from the provider's catalogue, not from the
operation's `is_retryable` flag: a Nexus write registered as retryable is still
attempted once and never dead-lettered.

**Writes and the HTTP client.** Go's HTTP client resends a request it considers
idempotent when a reused keep-alive connection fails before the answer, and the
`Idempotency-Key` header we forward makes a POST qualify. For Nexus, Transatel
and BT Wholesale writes the gateway stops this: the provider receives the write
at most once per attempt, still with its `Idempotency-Key` and other headers, and
a connection that drops after sending is recorded as `OUTCOME_UNKNOWN`. A write
with a body is sent so the client cannot rewind it. A write **with no body**
(possible through `/invoke` with no `payload`) is sent on a connection of its own,
closed after it (`Connection: close`), through a copy of the egress transport
with the same dialer, address checks, TLS settings, proxy and timeouts; if the
configured transport cannot be copied, such a write is refused with nothing sent.
A `307` or `308` cannot submit one of these writes again: the outbound (egress)
client refuses every redirect, a bodyless write's own client never follows one
whatever the policy, and a write with a body cannot be rewound to follow it.
Reads keep the configured redirect policy. Writes to providers with no interpreter
(Stripe, operator-registered connectors) keep the client's behaviour.

`Authorization`, `Cookie`, `Host`, framing headers and any `X-ZoikoNex-*` header
supplied in `headers` are stripped: a caller must not be able to override the
resolved credential or inject a second header through a CRLF.

Every attempt is written to `integration.connector_invocations` with its
correlation id, latency, attempt count and outcome. Request and response **bodies
are not stored** — only sizes, status and a truncated error (P0-7).

### Outbound webhooks — the TMF688 hub

So a tenant is told when something happens rather than polling for it. Direction
is ZoikoNex → tenant. Inbound provider webhooks are a different mechanism and are
documented below; they used to live in the payments service, which is now
superseded.

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `POST /v1/hub` | tenant | `{callback_url \| callback, event_types? \| query?, description?}` | `201 {subscription_id, signing_secret, …}` |
| `GET /v1/hub` | tenant | `?status` | `200 {subscriptions}` |
| `GET /v1/hub/{id}` | tenant | — | `200` · `404` |
| `PATCH /v1/hub/{id}` | tenant | `{status}` — `ACTIVE` or `PAUSED` | `200 {subscription}` |
| `DELETE /v1/hub/{id}` | tenant | — | `204` |
| `POST /v1/hub/{id}/rotate-secret` | tenant | — | `200 {signing_secret}` |
| `GET /v1/webhooks/deliveries` | tenant | `?subscription_id&status&limit` | `200 {deliveries}` |
| `GET /v1/webhooks/deliveries/{id}/attempts` | tenant | - | `200 {attempts}` - s7.2 attempt history |
| `POST /v1/events/publish` | `integration:events:publish` | platform event envelope | `202 {queued_deliveries, …}` |

`event_types` is an exact-match list; a trailing `*` gives a prefix match
(`billing.*`). Omit it to receive everything. `callback_url` must be `https`
with no embedded credentials.

**The `signing_secret` is returned once, at registration or rotation, and is not
retrievable afterwards.** Rotation has a **24-hour overlap window** (ED-2026-08 s9.2): we sign with the new
key immediately and advertise it in `X-ZoikoNex-Signing-Key-Id`, while the
previous secret stays valid on your side so you can migrate without verification
downtime. Accept either key during the overlap and key off that header.

**Verifying a delivery.** Each POST carries:

| Header | Meaning |
|---|---|
| `X-ZoikoNex-Signature` | `t=<unix>,v1=<hex hmac-sha256>` over `"<t>.<raw body>"` |
| `X-ZoikoNex-Timestamp` | The signed timestamp, also sent explicitly (ED-2026-08 s9.2) |
| `X-ZoikoNex-Signing-Key-Id` | Which key produced the signature - matters during a rotation overlap |
| `X-ZoikoNex-Event-Id` | Dedupe on this — retries may cross a slow success |
| `X-ZoikoNex-Event-Type` | Route without parsing the body |
| `X-ZoikoNex-Delivery-Id` | Matches a row in `GET /v1/webhooks/deliveries` |
| `X-ZoikoNex-Attempt` | 1 on first delivery, higher on a retry |

Check that `t` is recent (5 minutes is the reference tolerance) **before**
comparing the digest, and compare in constant time. The timestamp is inside the
signed material precisely so a captured delivery cannot be replayed indefinitely.

**Delivery guarantees — ED-2026-08 §8.** At-least-once, with a **24-hour
automated recovery window** from the first failed attempt. No exactly-once
promise: dedupe on `X-ZoikoNex-Event-Id`, and tolerate out-of-order arrival —
there is no global ordering guarantee unless an event-family contract in v3.0
provides one.

Backoff is a single algorithm, full jitter:

```
max_delay  = min(2h, 30s × 2^(retry_index - 1))
next_delay = Uniform(0, max_delay)
deadline   = first_failed_at + 24h
```

If the next delay would overshoot, exactly one final attempt is made **at** the
deadline rather than abandoning early. An internal attempt ceiling curbs
scheduler churn but never shortens the 24-hour entitlement.

**Outcome taxonomy (§8.3).** Every attempt is classified, and the class decides
what happens next:

| Response | `outcome_class` | Action |
|---|---|---|
| 2xx | `SUCCESS` | Done |
| 3xx | `CONFIGURATION` | **Never followed.** Alerts; treated as endpoint policy violation / SSRF risk |
| 400, 405, 413, 415, 422, 409 | `CONTRACT` | Parked after one attempt — the receiver will repeat the refusal |
| 401, 403 | `CONFIGURATION` | Alerts immediately, retries sparsely |
| 404 | `CONFIGURATION` | Retries, parks at deadline |
| 408, 425, 429 | `TRANSIENT` | Retries, honours `Retry-After` |
| 5xx | `TRANSIENT` | Retries; honours `Retry-After` on 503 |
| 410 ×3 consecutive | `TERMINAL` | Endpoint suspended, tenant reconfirmation required |
| TLS / egress refusal | `SECURITY` | Alerts. No insecure fallback |

Terminal outcomes are handed to the DLQ, where `POST /v1/dlq/{id}/reprocess`
replays them. Nothing is ever silently discarded.

**Isolation (§8.2).** A circuit breaker opens at ≥50% failure over the most
recent 20 attempts (minimum 10 observations), half-opens after 60s with a single
probe, closes after three consecutive successful probes, and re-opens with a
doubling cooldown up to 15 minutes on a failed probe. Concurrency is capped at 10
in-flight per endpoint and per-tenant overall. A breaker refusal **defers** a
delivery — it never consumes an attempt, moves the deadline, or deletes an event.

**Attempt history (§7.2).** `GET /v1/webhooks/deliveries/{id}/attempts` returns
one record per attempt: `attempt_no`, `outcome_class`, `http_status`,
`latency_ms`, `network_error_class`, `breaker_state`, `endpoint_version`,
`signing_key_id` and a bounded `response_fingerprint`. Response bodies are never
stored.

**Retention and erasure (§8.4).** Replay is available for 30 days by default,
subject to the controlling retention class, tenant policy, jurisdiction or legal
hold — 30 days is a ceiling, not authority to retain personal data unlawfully.
Once a payload has been erased, replay is refused with
`PAYLOAD_UNAVAILABLE_ERASURE`; the platform never fabricates an empty business
event to send in its place.

**Egress hardening (§9.1).** Callback URLs are validated at registration **and
again before every attempt**. Every resolved IP is checked, and the connection is
re-validated at dial time — so a DNS answer that changes after validation cannot
be reached. Loopback, private, link-local, CGNAT, multicast, reserved and cloud
metadata ranges are refused, along with any additional internal ranges supplied
by platform egress policy. Redirects are never followed. TLS certificate and
hostname validation are mandatory with no insecure mode. The platform egress
firewall is the independent second barrier; this application check is never the
only one.

`POST /v1/egress/validate` answers whether a destination would be permitted, and
it now asks that same guard. It previously used a second, weaker implementation
that validated and then forgot, checked only the first DNS answer, and never
re-checked at dial time — so the console could bless a URL the dispatcher would
refuse. There is one answer about a destination or the control does not exist
(INT-SEC-013). The response includes what the hostname resolved to at the moment
of the check, which is diagnostic rather than a promise: the guard re-validates
at dial time, and that is what closes the rebinding window.

### DLQ

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `POST /v1/dlq` | `integration:dlq:write` | `{connector_id, event_type, payload_json, failure_reason}` | `201 {dlq_id}` (PENDING) · `403 INSUFFICIENT_SCOPE` · `404` when `connector_id` is not one of the caller's connectors |
| `GET /v1/dlq` | tenant | — | `200 {records}` (pending) |
| `GET /v1/dlq/{id}` | tenant | — | `200` · `404` |
| `GET /v1/dlq/{id}/actions` | tenant | — | `200 {actions}` — who replayed it, who asked to write it off, who approved |
| `POST /v1/dlq/{id}/reprocess` | `integration:dlq:replay` | `{reason, case_reference}` | `200 {status: REPROCESSED, action}` |
| `POST /v1/dlq/{id}/write-off` | `integration:dlq:writeoff` | `{reason, case_reference}` | `202 {status: PENDING_APPROVAL, action}` |
| `POST /v1/dlq/actions/{action_id}/approve` | `integration:dlq:approve` | — | `200 {status: WRITTEN_OFF, action}` |

**Replay and write-off are governed actions (INT-REL-005/006).** Both were
previously unscoped `POST`s that took no body and recorded nothing.

`reason` (≥10 characters) and `case_reference` are mandatory on both, and the
acting identity is taken from the verified JWT — never from the body. Each action
is written to `integration.dlq_actions` in the same transaction as the state
change, and the evidence event names who authorized it and under what case, not
merely that a status changed. Replay re-reads the record under the caller's
current tenant scope, so an authorization that is no longer valid cannot be acted
on.

**A write-off takes two identities.** `POST /v1/dlq/{id}/write-off` opens it and
changes nothing; a *different* identity holding `integration:dlq:approve` has to
call the approve route before the record is abandoned. The rule is a CHECK
constraint on `dlq_actions`, not a comparison in the service, so granting both
scopes to one person surfaces as `409 MAKER_CHECKER_VIOLATION` rather than as a
silently self-approved write-off.

| Error | Meaning |
|---|---|
| `400 ACTION_REASON_REQUIRED` | `reason` shorter than 10 characters, or no `case_reference` |
| `403 ACTOR_UNKNOWN` | the token carries no identity the action can be attributed to |
| `409 MAKER_CHECKER_VIOLATION` | the approver is the requester |
| `404 ACTION_NOT_PENDING` | no write-off is awaiting approval under that action id |

---


### Events — the canonical envelope

Every event this service emits goes through the transactional outbox and is
wrapped in the locked platform envelope (`packages/platform/eventenvelope`)
before it is stored. The previous wrapper was a local struct carrying six of the
fifteen fields — no `event_version`, `schema_version`, `producer_service`,
`brand_id`, `causation_id`, `trace_id`, `idempotency_key` or `evidence_id` — so a
consumer could not tell which schema it was reading or which service emitted it
(INT-EVT-001/002).

**Event names are no longer defaulted.** The name mapping was a switch whose
default returned `integration.unknown.event.v1`. Fifteen event types were
reaching it — the whole onboarding and certification flow, the credential
lifecycle, the capability matrix, webhook subscription management, and both
failure events — each published under a name no consumer subscribes to, with
nothing reporting it.

Every emitted type now has a canonical name, and an unmapped one is an error at
write time rather than a silently unaddressable message. Because the outbox write
shares the transaction with the state change, that rolls the state change back
too, which is the correct outcome under INT-EVT-004: a domain change whose event
cannot be addressed has not happened as far as the rest of the platform is
concerned.

A name already in `domain.entity.action.vN` form passes through unchanged. Newer
call sites construct one directly, and the DLQ carries failed events belonging to
other domains that this service has no business renaming.


### Reconciliation — §28

The engine runs on the scheduler's interval and is not invoked over HTTP. What
matters operationally is how a run's status must be read:

| Status | Means |
|---|---|
| `MATCHED` | every leg the profile requires was compared and agreed |
| `DISCREPANCY_FOUND` | breaks found. Reported whatever the coverage was — a break in two legs is not less true for the third being unread |
| `INCOMPLETE_COVERAGE` | nothing wrong in what was read, and a required leg was unavailable. **Not a clean bill of health** |
| `FAILED` | the comparison could not run |
| `ENGINE_UNAVAILABLE` | no engine configured for a due profile |

**Three legs, and they do not share one key.** Platform and provider meet on the
reference the platform sent, which returns on the provider's event. Nexus is not
paired this way: each Nexus request carries its own fresh `partnerTransactionId`
(never the idempotency key), and its callbacks complete the invocation directly.
The ledger has never seen either reference — a journal entry points at a
payment aggregate this domain does not know about — so the ledger pairing matches
on `correlation_id`. Each pairing declares its own key; assuming one shared key
would produce a full set of false breaks.

| Leg | Source | Available when |
|---|---|---|
| `PLATFORM` | `integration.connector_invocations` | always |
| `PROVIDER` | `integration.inbound_webhook_events` | any inbound event exists — a poll-only provider legitimately has none |
| `LEDGER` | `finance-fabric-ledger` over HTTP | `LEDGER_URL` **and** `LEDGER_SERVICE_TOKEN` are set |

`ck_matched_requires_full_coverage` refuses a `MATCHED` row whose compared legs do
not cover its expected legs, so the claim cannot be made loosely.

**Findings that need no second leg.** An invocation whose outcome was `TIMEOUT`
or `OUTCOME_UNKNOWN` and which no final callback has since resolved is a
subscriber whose provider state nobody has established (INT-API-016). So is an
idempotency claim still `IN_FLIGHT` an hour after it was taken: the process
stopped mid-call (subject `claim:<connector_id>:<key>`). Both are P1. Requiring two legs to agree would mean a poll-only
integration never surfaces them. Same for one idempotency key with two different
recorded outcomes — either reuse across requests (INT-API-011) or one request
executed twice.

Exceptions live in `integration.reconciliation_exceptions` with owner,
materiality and aging. The same break found again increments `occurrence_count`
rather than inserting a second row: a break seen once may be timing, a break seen
twenty times is a defect, and two hundred rows for one problem is neither.
Materiality escalates on repetition and never de-escalates. Resolving one
requires an author and a note, by CHECK constraint.

| Method & path | Scope | Body | Response |
|---|---|---|---|
| `GET /v1/reconciliation/exceptions` | tenant | `?status=OPEN\|INVESTIGATING\|RESOLVED\|WRITTEN_OFF`, `?materiality=P1…P4`, `?limit=` (default 100, max 500) | `200 {exceptions}` — most material, then oldest, first |
| `PATCH /v1/reconciliation/exceptions/{id}` | `integration:reconciliation:resolve` | `{"status":"INVESTIGATING"}` or `{"status":"RESOLVED","resolution_note":"…"}` | `200` exception · `400 INVALID_INPUT` (no note, or over 1000 chars) · `404` · `409 INVALID_TRANSITION` · `409 CONCURRENT_UPDATE` |
| `GET /v1/incidents` | tenant | `?status=OPEN\|INVESTIGATING\|RESOLVED\|CLOSED`, `?limit=` | `200 {incidents}` — connector alerts (RUNBOOK §8.6) and reconciliation escalations, most severe then newest first |
| `PATCH /v1/incidents/{id}` | `integration:incident:write` | `{"status":"INVESTIGATING"}`, `{"status":"RESOLVED","resolution_note":"…"}` or `{"status":"CLOSED"}` | `200` incident · `400 INVALID_INPUT` · `404` · `409 INVALID_TRANSITION` · `409 CONCURRENT_UPDATE` |

**On-call rota** (migration 000041, RUNBOOK §8.12). Changes answer `204` unless
noted. Shift and contact ids are UUIDs; times are RFC 3339.

| Route | Scope | Input | Answer |
|---|---|---|---|
| `GET /v1/oncall` | `integration:oncall:read` | | `200 {settings, contacts, shifts, gaps, channels, last_run_at, running}`: `settings` is null before the first save, `shifts` covers 28 days, `gaps` is the next 7 days without level 1, `channels` is what can be sent on for this tenant (`SMS`, `EMAIL`) |
| `PUT /v1/oncall/settings` | `integration:oncall:write` | `{enabled, team_name, page_severities, ack_minutes, recovery_contact_id, reason, version}`; `version` 0 creates | `409 ONCALL_NOT_READY` (nobody reachable on duty at level 1, or no recovery contact) · `409 VERSION_CONFLICT` |
| `POST /v1/oncall/contacts` | `integration:oncall:write` | `{name, phone?, email?}`; phone is `+1` and ten digits, a line of this brand | `201 {contact_id}` |
| `PUT /v1/oncall/contacts/{id}` | `integration:oncall:write` | the same and `version` | a changed phone or email must be confirmed again · `409 VERSION_CONFLICT` |
| `DELETE /v1/oncall/contacts/{id}` | `integration:oncall:write` | | erases the phone and email · `409 CONTACT_IN_USE` |
| `POST /v1/oncall/contacts/{id}/code` | `integration:oncall:write` | `{channel}` | sends a 6-digit code, valid 10 minutes · `429 CODE_TOO_SOON` · `503 CHANNEL_UNAVAILABLE` |
| `POST /v1/oncall/contacts/{id}/confirm` | `integration:oncall:write` | `{channel, code}` | `400 CODE_NOT_ACCEPTED`; five tries per code |
| `POST /v1/oncall/shifts` | `integration:oncall:write` | `{shifts: [{level, contact_id, starts_at, ends_at}]}`, 1 to 200, all or none | `409 SHIFT_OVERLAP` · `409 CONTACT_NOT_CONFIRMED` |
| `DELETE /v1/oncall/shifts/{id}` | `integration:oncall:write` | | removes a future shift; ends a running one now |
| `GET /v1/incidents/{id}/page` | tenant | | `200 {status, step, next_at, acknowledged_by, acknowledged_at, messages}` · `404` when nobody was told |

**Incident events** (outbox, same transaction as the incident row) are for other
systems that follow incidents without polling:

| Event | When | Payload |
|---|---|---|
| `integration.incident.opened.v1` | an alert or reconciliation escalation opens an incident | `incident_id, partner_name, severity, title, description, opened_at` |
| `integration.incident.status_changed.v1` | `PATCH /v1/incidents/{id}` | `incident_id, severity, title, from_status, to_status, changed_by, changed_at` — no resolution note (free text; read the incident) |

Allowed transitions: `OPEN → INVESTIGATING` (the caller becomes owner),
`OPEN|INVESTIGATING → RESOLVED` (the caller, time and note are recorded). The
actor comes from the token, never the body. `WRITTEN_OFF` is not reachable here:
a write-off accepts a break rather than explaining it and needs a second identity.
Incidents move `OPEN → INVESTIGATING → RESOLVED` (note required) `→ CLOSED`,
each change attributed (migration 000028). While an incident is `OPEN` or
`INVESTIGATING`, the same condition raises no new one; resolving it re-arms the
alert. Nothing reopens — a recurrence is a new incident.


### Mapping registry — INT-ARC-012

| Method & Path | Scope | Body / Query | Success |
|---|---|---|---|
| `POST /v1/connectors/{id}/mappings` | `integration:mapping:write` | `{mapping_name, version, mapping_spec_url?, mapping_spec_hash?}` | `201 {mapping}` — always unregistered |
| `GET /v1/connectors/{id}/mappings` | tenant | — | `200 {mappings}` with `entry_count` |
| `POST /v1/mappings/{id}/entries` | `integration:mapping:write` | `{entries:[{entry_kind, canonical_value, provider_value, notes?}]}` | `201 {entries}` · `422 BLOCKED_INTERNAL_SKU` when a canonical or provider value is `DXT0001` or `DXT0002` (issue #226) |
| `GET /v1/mappings/{id}/entries` | tenant | `?entry_kind` | `200 {entries}` |
| `POST /v1/mappings/{id}/register` | `integration:mapping:approve` | `{override_reason?}` | `200 {mapping}` · `403 OVERRIDE_NOT_PERMITTED` · `409 SELF_REGISTRATION` |
| `DELETE /v1/mapping-entries/{id}` | `integration:mapping:write` | — | `200` — deactivated, not deleted |

`integration_mapping_versions` has existed since migration 000010 and had **no
writer at all** — one `SELECT` and nothing else. So a mapping could be declared to
exist and never given contents, which meant every translation in this service was
either absent or embedded in code: exactly what the table's own `is_registered`
comment says is a certification failure.

**An unregistered mapping does not resolve.** The condition is in the SQL, not a
check afterwards, so a caller cannot resolve through one by forgetting to look.

**Registration takes a second identity.** A plan mapping decides what a subscriber
is billed for, which makes it a financial mapping under INT-MON-006 — the author
does not attest their own work, and `POST .../register` answers
`409 SELF_REGISTRATION` if they try. The database carries the same rule as a CHECK
constraint: `is_registered` cannot be true without a `registered_by`.

**Super-admin override (migration 000035).** A super-admin may register a mapping
they wrote by sending `{"override_reason": "..."}` (10 to 500 characters), as they
may run an activation alone (000032). The reason is stored as
`registration_override_reason` and returned with the mapping, so a solo
registration is never indistinguishable from an independent one. A reason from
anyone else is refused with `403 OVERRIDE_NOT_PERMITTED`. The override lifts only
the separate-person rule: an empty or already registered mapping is still refused.

**Both directions must stay unambiguous.** Two unique indexes, and the reverse one
is the easy one to omit: if two canonical products both mapped to `TMO_UNL_50`,
reading a subscriber back could not say which product they are on, and the
adapter would have to guess. A guess there misreports what a customer bought. The
conflict answers `409 MAPPING_AMBIGUOUS` and says which direction collided.

**Entries are deactivated, never deleted.** A mapping that was once in force is
what explains a historical translation — why an invoice from March says what it
says (INT-MAP-006). Changing a pair means deactivating it and adding a new one.

| Kind | Translates |
|---|---|
| `PLAN` | canonical product reference ↔ provider plan code |
| `FEATURE` | canonical feature reference ↔ provider SOC |
| `BILLING_CODE` | canonical billing code ↔ provider billing code |
| `STATUS` | canonical service state ↔ provider status string |
| `RESULT_CODE` | canonical error class ↔ provider result code |


### Provider result-code registry — ZN-INT-IDD-001 §8

What each provider result code means is data, imported per connector from the
provider's own documents. The Nexus reference file — MVNOC's codes, T-Mobile's
GENS table and the port reason codes — is
`reference-data/nexus/result-codes.json`.

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `GET /v1/connectors/{id}/result-codes` | tenant | — | `200 {result_codes, count}` |
| `POST /v1/connectors/{id}/result-codes/import` | `integration:mapping:write` | `{source_document, source_version?, result_codes:[{code, message_match?, code_family, severity, outcome_class, provider_resubmittable?, requires_escalation?, message, reason?, action_to_fix?}]}` | `200 {created, updated, unchanged}` · `422` names the failing row · `404` |
| `POST /v1/connectors/{id}/reference-data/apply` | `integration:mapping:write` **and** `integration:connector:write` | — | `200 {status: APPLIED, source_document, source_version, result_codes: {created, updated, unchanged}, rate_policies: {set, unchanged}}` · `4xx/5xx {status: PARTIAL, code, message, retry_safe, source_document, source_version, result_codes}` codes applied, policies not · `422 NO_REFERENCE_DATA` · `404` |

**`reference-data/apply`** applies the documents this service ships for the
connector's provider (today: `nexus`) — its result codes and its rate policies —
through the same code as the two upload endpoints. Use it instead of uploading
the files. It **resets** to the shipped values: a code or policy corrected by
hand since is overwritten. Unchanged rows and policies are not rewritten, so
re-applying creates no new versions or events. A `PARTIAL` answer carries the
rate-policy failure's own status and code; `retry_safe` is true only for an
internal error.

An import upserts by `(code, message_match)` and is all-or-nothing. Unchanged
rows are not rewritten, so a row's `version` and `updated_at` mean "when this
code's meaning last changed". Rows absent from an import are left alone.
`message_match` distinguishes one code with several meanings (T-Mobile
`GENS-0322` is an error for an incompatible product and a warning for an
auto-added SLO). A `WARNING` row must classify as `SUCCESS` or `PENDING`.

T-Mobile's "Retriable" column means *correct the request and resubmit*; it is
kept as `provider_resubmittable` and never drives automatic retry.

### Provider certification readiness — §31

| Method & Path | Scope | Success |
|---|---|---|
| `GET /v1/connectors/{id}/certification-readiness` | tenant | `200 {connector_id, connector_status, readiness, operations_registered, operations_certified, note}` |
| `POST /v1/connectors/{id}/operations/seed` | `integration:connector:write` | `200 {status: "SEEDED", result: {connector_id, registered[], already_present[], failed?}, note}` · `207 {status: "PARTIAL", result, error}` |

Reports gate G1–G8 status for a connector, **computed from the state of the code**
rather than maintained by hand. Hand-maintained readiness lists drift, and they
drift optimistically — a gate stays marked passed because it passed once, on a
different version, against a different provider response.

No gate can be reported as `PASSED`. The vocabulary is:

| Status | Meaning |
|---|---|
| `BLOCKED` | a prerequisite is missing and no code-side work exists yet |
| `PARTIAL` | the code-side work is done; something outside the code is needed — a credential, test data, an answer from the provider |
| `READY_TO_ASSESS` | everything this process can verify is verified. Still not passed: passing requires evidence recorded against the connection |

**Transatel connectors** (`provider_name = transatel`, Zoiko Mobile UK, #72) get a
different `readiness` body: the brand pack **M01–M09** and cross-cutting pack
**X01–X09** from the Seven-Brand Integration Handoff, as
`{provider, api_version, captured_fixtures, implemented_operations[], tests[{id, name, status, blockers[], done[]}], activatable, why_not}`.
`status` is `BLOCKED` or `READY_TO_ASSESS` only. What it reads: the adapter's implemented
operations and pinned API version, captured fixtures, the connector's credentials,
UAT test subscribers, active registered PLAN mapping entries, and whether the
provider circuit breaker is wired. `api_version` is the public spec version the adapter
follows (1.43). Every test is `BLOCKED` today: which APIs our account may call is
unconfirmed and no response from our account has been captured.
Any other provider still gets `422 NO_READINESS_REPORT`.

`activatable` is the only summary worth acting on, and `why_not` gives the
earliest open gate's first blocker rather than a percentage that reads like
progress.

The seed route bulk-registers the adapter's whole catalogue, everything
`UNCERTIFIED`. There is no parameter to change that: certification means a gate
was exercised against the provider, and a bulk registration exercises nothing.


### Onboarding, UAT and guardrails — ZN-INT-IDD-001 §3, §9, §15

The governed path from a registered connector to live service. Every route is
tenant-scoped; every write emits an evidence event.

**Credentials and activation**

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `POST /v1/connectors/{id}/credentials` | `integration:credential:write` | `{environment, credential_type, …material}` — `environment` (`SANDBOX`/`PRODUCTION`) required, never defaulted (`400`); `JWT_PASSWORD_GRANT`: `{username, password, login_url}` (https) | `201` metadata only |
| `DELETE /v1/credentials/{id}[?compromised=true]` | `integration:credential:write` | `{note}` | `200 {credential_id, status}` — `REVOKED`, or `COMPROMISED` with `?compromised=true` (the note is kept as `compromise_note`) |
| `GET /v1/connectors/{id}/credentials` | tenant | — | `200 {credentials}` (fingerprint, hint; never the secret) |
| `PATCH /v1/connectors/{id}/commercial-details` | `integration:connector:write` | any of the nine §4.1 fields; a blank or absent one keeps its value | `200` connector · `404` · `409` past SANDBOX, or a PRODUCTION request is open · `422` bad value or nothing changed |
| `POST /v1/connectors/{id}/activation-requests` | `integration:connector:write` | `{environment, adapter_version?}` — `environment` required (`400`); `Idempotency-Key` required | `201 {activation, required_approvals}` · `409` one already open · `422` no credential / no test subscribers / topology incomplete |
| `GET /v1/connectors/{id}/activation-requests` | tenant | — | `200 {activations, required_approvals}` with `approvals[{approval_role, approver_identity, decision, note}]` |
| `POST /v1/activations/{id}/qualification` | `integration:connector:qualify` | `{suite, digest, passed, override_reason?}` — `suite`, `digest`, `passed` required | `200` · `403 OVERRIDE_NOT_PERMITTED` · `409` the maker may not record it · `422` |
| `POST /v1/activations/{id}/approvals` | per role | `{role, decision, note?, override_reason?}` — `decision` is required and must be `APPROVED` or `REJECTED`; it is never defaulted (`400`) | `200` · `403 OVERRIDE_NOT_PERMITTED` · `409` role already decided, or this identity already signed another role |
| `POST /v1/activations/{id}/activate` | `integration:connector:activate` | `{override_reason?}` (body optional) | `200` · `403 OVERRIDE_NOT_PERMITTED` · `409` |
| `POST /v1/activations/{id}/withdraw` | `integration:connector:write` | `{reason}` | `200` WITHDRAWN · `409` already closed |

- **One request open** per connector and environment; withdraw one that can no
  longer complete. A `SANDBOX` request needs the connector in `DRAFT`,
  `CONTRACTED` or `SANDBOX`.
- **Qualification, then approvals.** Approvals are refused until qualification
  has passed, and qualification cannot be re-recorded once anyone has approved —
  approvers sign off specific evidence.
- **Approvals are independent and final.** Each role is decided once, by a
  different identity from every other role; the maker cannot approve, and
  neither the maker nor any approver can be the checker.
- **Super-admin override.** A caller with `role_platform_admin`,
  `Platform Owner` or `super_admin` **and** identity-tenancy's
  `platform_tenant: true` claim may send `override_reason` (10 to 500
  characters) on qualification, approval and activation to act alone: it lifts
  only the different-person rules above. Qualification must still pass, every
  role is still decided once, and every mandatory role must be decided. The
  reason is stored on the stage it was used for (`qualification_override_reason`,
  `approvals[].override_reason`, `checker_override_reason`) and carried on the
  stage's event as `override`. It is empty when the rules held. Anyone else
  sending a reason gets `403 OVERRIDE_NOT_PERMITTED`; a reason out of range gets
  `422`.
- **`SANDBOX` opens UAT; it never goes live.** A sandbox request, once activated,
  moves the connector to `SANDBOX`. Only a `PRODUCTION` request certifies and
  activates, and it re-checks the topology at activation time.
- **`uat_mode`** (set at registration) says how UAT runs:
  `PROVIDER_SANDBOX` (the provider has a sandbox — sandbox credential) or
  `PRODUCTION_TEST_SUBSCRIBERS` (MVNOC Nexus — no sandbox: UAT uses the
  production credential and needs at least one registered test subscriber).

**UAT on production.** A `SANDBOX` connector with
`uat_mode: PRODUCTION_TEST_SUBSCRIBERS` can be invoked, but:
every subscriber a call names (MSISDN/ICCID anywhere in the body, including
`newIccid` and batch lists) must be a registered test subscriber; a
state-changing call naming none is refused; operations need not be certified
yet (`REVOKED` is still refused); and every call is flagged `is_uat` on the
ledger so billing and revenue assurance never mistake it for a customer's.
Anything the gateway cannot read in full is refused in UAT: query parameters,
path parameters named like an identifier, repeated JSON keys, non-JSON bodies.
Outside UAT, a Nexus body with a repeated key is refused too, and every body is
re-encoded before sending, so what is sent is exactly what was checked.

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `GET /v1/connectors/{id}/test-subscribers` | tenant | — | `200 {test_subscribers[{test_subscriber_id, identifier_type, identifier_last4, label, expires_at}]}` |
| `POST /v1/connectors/{id}/test-subscribers` | `integration:connector:write` | `{identifier_type: MSISDN\|ICCID, identifier, label, expires_at?}` | `201` · `409` already registered |
| `DELETE /v1/connectors/{id}/test-subscribers/{subscriber_id}` | `integration:connector:write` | — | `204` |

The identifier is accepted once and never returned or logged: it is stored as an
HMAC under `SUBSCRIBER_HASH_KEY` plus the last four digits.

**Rate policies** — the provider's limits as data, enforced across replicas (a
Postgres reservation under an advisory lock, timed by the database clock). Each
attempt that will reach the provider takes a slot immediately before it is sent,
so a call refused locally spends nothing. Budgets are kept per (connector,
policy name), so re-applying a policy file does not reset them. MVNOC's are in
`reference-data/nexus/rate-policies.json`.

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `GET /v1/connectors/{id}/rate-policies` | tenant | — | `200 {rate_policies}` |
| `PUT /v1/connectors/{id}/rate-policies` | `integration:connector:write` | `{rate_policies:[{policy_name, scope: CONNECTOR\|SUBSCRIBER, applies_to:[effect class\|ANY_WRITE], max_requests, window_seconds, min_interval_seconds, source_reference}]}` | `200` — creates or replaces by name, all or nothing; a replaced limit is kept as history |
| `DELETE /v1/connectors/{id}/rate-policies/{policy_id}` | `integration:connector:write` | — | `204` |

**Brand authorizations** — a sub-brand writes through its parent brand's
connector only once the carrier's approval (T-Mobile Third-Party Reseller
application) is recorded. Writes made in a sub-brand's context without one are
refused.

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `GET /v1/connectors/{id}/brand-authorizations` | tenant | — | `200 {brand_authorizations}` |
| `POST /v1/connectors/{id}/brand-authorizations` | `integration:connector:activate` | `{authorized_brand, authorization_reference, authorized_on: YYYY-MM-DD, expires_on?}` | `201` · `409` already authorised |
| `DELETE /v1/connectors/{id}/brand-authorizations/{authorization_id}` | `integration:connector:activate` | — | `204` |

**Invoke refusals from the guardrails**

| HTTP | `code` | Meaning |
|---|---|---|
| `403` | `UAT_SUBSCRIBER_NOT_ALLOWED` | UAT call names a subscriber that is not a registered test subscriber, or names none |
| `403` | `UAT_REQUEST_UNREADABLE` | UAT call whose targets cannot be read in full (query parameters, repeated keys, non-JSON) |
| `403` | `BRAND_NOT_AUTHORIZED` | Sub-brand without a recorded carrier authorization |
| `429` | `RATE_LIMITED` | A rate policy refused; `Retry-After` says when the bucket has room |
| `503` | `MISCONFIGURED` | A guardrail cannot run (e.g. `SUBSCRIBER_HASH_KEY` unset); the call is refused, never let through unchecked |

### Provider callbacks — ZN-INT-IDD-001 §7, Appendix A

MVNOC Nexus pushes notifications (activation, port-in / update / change-MSISDN,
auto-renewal, usage threshold, port-out validation and deactivation, device swap,
roaming, SMS reply, batch completion). Nexus signs nothing and sends no auth
header, so each connector gets its own endpoint whose URL embeds a secret, plus
a source-address allowlist.

| Method & Path | Scope | Body | Success |
|---|---|---|---|
| `POST /v1/connectors/{id}/callback-endpoints` | `integration:connector:activate` | `{allowed_source_cidrs?:[…], enforce_source_allowlist?: true, port_out_unavailable_code?: "6H", redelivery_window_seconds?: 900, rotate?: false}` | `201 {endpoint, url_path, url?}` — **the URL contains the secret and is shown only now** · `409 CALLBACK_ENDPOINT_EXISTS` when one is active and `rotate` is not `true` · `422 CALLBACKS_NOT_SUPPORTED` for a provider with no callback receiver (only `nexus` and `transatel` have one) |
| `GET /v1/connectors/{id}/callback-endpoints` | tenant | — | `200` endpoint (no secret) · `404` none |
| `PUT /v1/connectors/{id}/callback-endpoints/{endpoint_id}` | `integration:connector:activate` | any of the create fields but `rotate` | `200` |
| `GET /v1/connectors/{id}/callback-refusals` | tenant | — | `200 {refusals[{refusal_id, connector_id, callback_endpoint_id, source_address, reason, refusal_count, first_seen_at, last_seen_at}]}` — callbacks that presented the endpoint's secret from an address not on its allowlist, one row per source, newest first (max 200). **Not an allowlist to copy:** confirm each address with the provider first. A wrong secret is never recorded. |
| `GET /v1/connectors/{id}/callbacks` | tenant | `?limit` | `200 {callbacks[{callback_id, request_type, provider_transaction_id, batch_id, result_code, result_class, outcome, outcome_final, matched_invocation_id, status, answered_code, received_at, delivery_count}]}` |
| `POST /v1/callbacks/nexus/{endpoint_id}/{token}` | **public** (URL secret + allowlist) | the provider's notification | `200` the reply Nexus expects · `401` token · `403` source · `404` endpoint (also a malformed id) |
| `POST /v1/callbacks/transatel/{endpoint_id}/{token}` | **public** (URL secret + allowlist + `X-TSL-Signature-256`) | a Transatel event `{header:{eventId, eventType, eventDate}, body:{…}}` | `204` stored · `401` token or signature (missing, or not HMAC-SHA256 of the raw body keyed by the URL token) · `403` source · `404` endpoint |

Endpoint settings:

- **A field left out keeps its value** (on create: the safe default — allowlist
  enforced and empty, fallback `6H`, window 900 s). An explicit empty
  `allowed_source_cidrs` list means "accept from nowhere".
- **Rotation is explicit.** `rotate: true` retires the active URL and issues a
  new one, keeping every setting the body does not change. Without it, a create
  while an endpoint is active is a `409`, so a retried request cannot kill the
  URL MVNOC holds.
- `port_out_unavailable_code` must be a port-out response code the provider
  lists and can never be `7A` in any spelling (`422 VALIDATION_FAILED`; the
  database refuses it too).
- `redelivery_window_seconds` (1 – 604800): see redeliveries below.

Receiving:

- With `enforce_source_allowlist` on and no addresses, **every callback is
  refused** — the safe state until MVNOC supplies the addresses it sends from.
- **The URL secret is never logged.** This service logs callback paths as
  `/v1/callbacks/{provider}/{endpoint_id}/***`, and masks any segment that is not
  a provider name or an endpoint id. Load balancer, ingress and WAF access
  logs in front of it **must redact the same segment** — a logged URL is a
  usable one.
- Notifications are stored **before** they are acknowledged; a storage failure
  answers `500` so the provider's redelivery is the retry.
- **Redeliveries** are recognised by a digest of the body and counted on the
  original (`delivery_count`), acknowledged, not re-published. A notification
  that answers one of our requests (`partner-transaction-id` or `batchId`) is
  the same notification whenever it repeats. One that does not (device swap,
  SMS reply, roaming…) can legitimately repeat byte for byte, so it is a
  redelivery only within the endpoint's `redelivery_window_seconds`; after
  that it is stored and published as a new event. Events carry
  `payload_digest` so consumers can de-duplicate too.
- A notification carrying `partner-transaction-id` **completes the invocation**
  that sent it: `completed_outcome` / `completed_result_code` /
  `completion_final` on the ledger row. Success and a refusal are final; a
  port **held for resolution** (`status: ResolutionRequired`, e.g. `GENS-0047`
  `1B-WORK_LOAD` or `8A-…`) is recorded as a non-final refusal, and the
  notification that follows for the same request replaces it. A notification
  arriving after the final word is stored as `SUPERSEDED` and changes nothing.
- A notification that arrives **before** the invocation it answers has been
  written is stored `UNMATCHED`; writing the invocation applies it (published
  as `integration.provider_callback.matched.v1`). If that fails, the provider's
  redelivery applies it.
- Each notification is published as `integration.nexus.<type>.received.v1`
  (e.g. `integration.nexus.activate_subscriber.received.v1`); unknown types as
  `integration.nexus.unknown_notification.received.v1` and logged.
- **What is stored and published is an allowlist per notification type** — the
  fields Appendix A shows, nothing else. Never kept: port-out account number,
  password, name and address; the text of an SMS reply (its SHA-256 and length
  instead). Fields not on the list are dropped and only their paths are kept
  (`_omitted`, storage only), so a new MVNOC field is visible without its value
  being stored. Of an unknown type only the routing fields are kept. No IMSI is
  kept. An MSISDN or ICCID, at any depth, is stored and published only as
  `<field>Hmac` (HMAC-SHA256 under `SUBSCRIBER_HASH_KEY`, the same key and
  normalisation as UAT test subscribers) and `<field>Last4`; without the key,
  only `<field>Last4`. A consumer that needs the number itself must get it from
  the domain that owns the subscriber, not from this event.
- **Port-out validation is answered synchronously and never approved blindly.**
  Only the port-out validator in customer-account (`POST /v1/port-out-validations`,
  RUNBOOK §8.8) can answer `7A`; with it unconfigured, unreachable, or with
  an unlisted answer, the reply is the
  endpoint's `port_out_unavailable_code`. Every validation is stored and
  published, including a carrier asking again; an approval that cannot be
  recorded is not given (the fallback is answered instead). The account
  password is passed to the validator and never stored, logged or evented.
- **A SIM change is sent only after the line's SIM-change lock is checked**
  (D08). `POST /v1/connectors/{id}/invoke` with a SIM-change operation asks
  customer-account first, for the `msisdn` in the body. Refusals, with nothing
  sent: `403 SIM_CHANGE_LOCKED` (lock on, or line not registered),
  `400 SIM_CHANGE_UNVERIFIABLE` (no `msisdn`), `503 SIM_CHANGE_CHECK_UNAVAILABLE`
  (customer-account not configured or not answering). RUNBOOK §8.8.
- **A Nexus line cancellation is sent only after each line's account lock is
  checked** (47 CFR 64.6402(k)). `nexus_subscriber_deactivate` and
  `nexus_subscriber_deactivate_batch` ask customer-account about every `msisdn`
  in the body; one locked line refuses the whole batch. Refusals, with nothing
  sent: `403 LINE_CANCELLATION_LOCKED`, `400 LINE_CANCELLATION_UNVERIFIABLE` (a
  line without its `msisdn`, or an unreadable body),
  `503 LINE_CANCELLATION_CHECK_UNAVAILABLE` (customer-account not configured or
  not answering). RUNBOOK §8.8.

### Connector lifecycle — §11

```
DRAFT → CONTRACTED → SANDBOX → CERTIFIED → ACTIVE ↔ SUSPENDED
                                         → DECOMMISSIONING → ARCHIVED
```

Only `ACTIVE` processes production traffic, and **`ACTIVE` is reachable only
from `CERTIFIED` or `SUSPENDED`**.

That gate is new, and it closes a bypass. `POST /v1/connectors/{id}/activate` was
an unscoped route calling a transition that accepted `DRAFT`, so the whole
activation-request → qualification → approval flow could be skipped by one call
— while the onboarding code documented itself as "the only path that flips a
connector to ACTIVE". Only that flow issues `CERTIFIED`, after every §10
condition has been checked and a second identity has approved, so it is now
actually the only path.

`certified_at` and `certified_by` are written by the same update as the state
change, so a `CERTIFIED` connector always carries the record of who certified it
(INT-LCM-004). Certification cannot be re-stamped on a connector that is already
live.

| Transition | Route | Scope | From |
|---|---|---|---|
| Activate / resume | `POST /v1/connectors/{id}/activate` | `integration:connector:activate` | `CERTIFIED`, `SUSPENDED` |
| Suspend | `POST /v1/connectors/{id}/suspend` | `integration:connector:write` | `ACTIVE` |
| Retire | `POST /v1/connectors/{id}/retire` | `integration:connector:write` | `SUSPENDED` |
| Certify | *(no route)* | — | issued by the approval flow only |

All three previously carried no scope at all; INT-LCM-013 puts a change to the
production call surface behind elevated permissions.

`RETIRED` remains a valid terminal state. Rows already carry it and rewriting
historical state to fit a new vocabulary is not something a migration should do;
`DECOMMISSIONING → ARCHIVED` is the INT-LCM-007 path for new work, and archiving
is never a deletion (INT-LCM-008).

**Scope (INT-ARC-015).** Connectors and connections now declare `scope_type` of
`PLATFORM`, `PARTNER` or `TENANT`. `TENANT` is the default and the safe one:
shared infrastructure is declared rather than inferred. A shared scope still
carries no cross-tenant data authority on its own (INT-ARC-016) — which tenant a
record belongs to is decided per record by `integration.tenant_routing_keys`.


### External Identifier Registry — §9

A provider's identifier is a *reference*, never a ZoikoNex primary key. The
registry is where the two are bound, and the table has existed since migration
000009 with no code referencing it at all — so until now an external id resolved
to a canonical resource nowhere.

| Method & Path | Scope | Body / Query | Success |
|---|---|---|---|
| `POST /v1/external-identifiers` | `integration:mapping:write` | `{partner_id, external_resource_type, external_id, canonical_resource_type, canonical_id, source_reference, mapping_version, connection_id?, interface_id?}` | `201 {mapping}` |
| `GET /v1/external-identifiers` | tenant | `?partner_id&limit` | `200 {mappings}` — includes tombstoned |
| `GET /v1/external-identifiers/resolve` | tenant | see below | `200` · `404` |
| `POST /v1/external-identifiers/{id}/tombstone` | `integration:mapping:write` | `{reason}` | `200 {mapping}` |

**Resolution goes both ways**, chosen by which parameters you supply:

```
?partner_id=&external_resource_type=&external_id=   → what their id means here
?canonical_resource_type=&canonical_id=             → what they call our resource
```

The first returns one mapping, because INT-MAP-001 binds an external id to
exactly one canonical resource. The second returns a list: several partners may
each hold their own reference to the same order, and that is not a conflict.

The canonical target is not restricted to the commercial chain. INT-MAP-001
allows any tenant-owned resource — `Order`, `Invoice`, `Payment`, `Product`,
`KYCCase`, `Settlement` — as well as `Customer`, `Subscriber` and the rest of
`Tenant → Brand → Customer → Account → Subscriber → SIM → Device`.

**Lineage is mandatory (INT-MAP-006).** `source_reference` (the event, file or
message the mapping came from) and `mapping_version` (the MappingDefinition in
force) are required, not optional. A mapping whose provenance is unknown cannot
be explained months later, which is the point of keeping one.

**Reuse is a hard conflict (INT-MAP-004).** Re-registering an *identical*
mapping succeeds and returns the original unchanged — a partner feed replaying
is ordinary traffic, and the first registration keeps its lineage and
`effective_from`. Registering the same external id against a **different**
canonical resource answers `409 EXTERNAL_ID_CONFLICT` and is never resolved by
overwriting. The rule is a partial unique index on active rows, so two workers
processing the same feed cannot both pass a prior existence check and have one
silently win.

**Tombstoning, not deletion (INT-LCM-007/008).** Decommissioning a partner
retires its mappings with a mandatory reason. The row stays — the evidence of
what it once pointed at has to survive — and because the index binds only active
rows, the external id becomes available again for whatever succeeds that partner.


### Inbound webhooks — the §17.1 gateway

`POST /v1/webhooks/inbound/{connection_id}`

The only **public** route on this service: a provider carries no ZoikoNex JWT, so
authenticity comes from the provider's own signature over the raw request bytes
instead. Every other control the auth chain would apply is applied inside the
handler, in the order INT-WHK-001 sets out.

| Header | Notes |
|---|---|
| `Stripe-Signature` / `X-ZoikoNex-Signature` | `t=<unix>,v1=<hex>` over `"<t>.<raw body>"`. The endpoint's registered scheme decides which is expected; several `v1` values are accepted so a secret rotation does not drop traffic. |
| `X-Correlation-Id` | Optional. Carried onto the receipt and any quarantine record. |

What happens to a delivery, in order. Nothing reaches a business domain until all
four pass:

1. **Endpoint** — an active `inbound_webhook_endpoints` row for this connection
   and environment, on a connection not in `INBOUND_DISABLED`, `QUARANTINE` or
   `DISABLED` and not kill-switched. Otherwise `404 UNKNOWN_ENDPOINT`. Unknown
   and disabled are deliberately indistinguishable.
2. **Signature and replay window** — verified against *this endpoint's* secret,
   not a global one, within ±5 minutes by default (per-endpoint override
   30–3600s). Failure is `401 SIGNATURE_INVALID`, quarantined as
   `SECURITY_FAILURE`, and **not** placed on a replayable DLQ.
3. **Schema** — the body is parsed only after it verifies. A payload with no
   provider event id is `400 SCHEMA_INVALID`: without a dedup key, at-least-once
   delivery would become at-least-once processing.
4. **Tenant** — resolved server-side. On a `DEDICATED_TENANT` connection the
   binding is the answer; on `SHARED_PARTNER_MULTI_TENANT` a registered
   `tenant_routing_keys` row maps a trusted routing attribute to a tenant. A
   `tenant_id` in the payload can only *contradict* the resolution, never make
   one. Failure is `422 TENANT_UNRESOLVED`, quarantined as `TENANT_AMBIGUITY`
   with no tenant on the record — there is no default tenant.

Then the verified bytes are recorded in `integration.inbound_webhook_events`
before the response is written, and `integration.webhook.received.v1` goes to the
outbox for asynchronous processing. That event carries the receipt's identity and
the provider's event id — never the provider's payload, which the consuming
adapter reads and maps through its own ACL.

| Response | Meaning |
|---|---|
| `200 {"status":"ACCEPTED","duplicate":false,"inbound_event_id":"…"}` | Recorded and queued. |
| `200 {"status":"ACCEPTED","duplicate":true}` | Already received on this connection. A provider retry is ordinary at-least-once traffic, so it is acknowledged rather than errored — which would keep it retrying. |
| `401` `422` `400` | Refused and quarantined; see the four steps above. |
| `413 PAYLOAD_TOO_LARGE` | Body over 1 MiB. |
| `503 MISCONFIGURED` | `WEBHOOK_SECRET_ENC_KEY` is unset, so no signature can be checked. |

Quarantine records keep a `sha256:` digest of the refused body, not the body: it
failed verification, so it is unauthenticated input of unknown provenance that
may carry personal data. Headers kept alongside it are an allowlist —
`User-Agent`, `Content-Type`, `X-Correlation-Id`, `X-Forwarded-For` — so
`Authorization`, cookies and the signature itself are absent by construction.

### Connections, kill switch, health, AS2 and mTLS — INT-EXT-001

| Method | Path | Scope | Body / response |
|---|---|---|---|
| GET | `/v1/connections` | tenant | `{connections: [...]}`: each has `scope_type`, and `kill_switch_reason` / `kill_switched_at` once switched |
| POST | `/v1/connections/{id}/kill-switch` | `integration:connector:write` | `{reason}` (required, ≤500). Sets `DISABLED` and `kill_switched_at`. Inbound webhooks for the connection are refused from then on. A repeat press keeps the first time and reason. `404` if it is not the tenant's connection |
| GET | `/v1/connections/{id}/health` | tenant | Latest snapshot: `health_state`, `availability_pct` / `error_rate_pct` (exact decimal strings), `latency_p95_ms`, `dlq_depth`, `sampled_at`… `404` = never probed, which is **not** healthy |
| GET | `/v1/b2b/as2/partners` | tenant | `{as2_partners: [...]}`: `as2_id_local`, `as2_id_remote`, `partner_url`, signing / encryption / MDN settings, `cert_expires_at` |
| GET | `/v1/security/mtls-profiles` | tenant | `{mtls_profiles: [...]}`: `connection_id`, `risk_tier`, vault paths, `tls_min_version`, cert and rotation dates |
| POST | `/v1/security/mtls-profiles` | `integration:connector:write` | see below |

`POST /v1/security/mtls-profiles` registers a profile against **one of the
tenant's connections**. Certificates stay in Vault; the profile records only
where they are:

```json
{
  "connection_id": "uuid",                 // required, the tenant's connection
  "client_cert_vault_path": "secret/...",  // required, ≤500, a path, never PEM
  "ca_bundle_vault_path": "secret/...",    // required, ≤500
  "server_name_indicator": "partner.example", // optional
  "risk_tier": "HIGH",                     // optional: HIGH (default) | MEDIUM | LOW
  "tls_min_version": "TLS1.3"              // optional: TLS1.3 (default) | TLS1.2
}
```

`201 {mtls_profile_id, status: "ACTIVE"}`; `400 INVALID_INPUT` naming the
field; `404 NOT_FOUND` when the connection is not the tenant's. The earlier
`{profile_name}` body never worked: the table has no such column, so every
call failed with a 500.


## 6. Error envelope

```json
{ "code": "VALIDATION_ERROR", "message": "invalid connector state transition", "details": {}, "correlation_id": "…", "retryable": false }
```

| HTTP | `code` | Meaning |
|---|---|---|
| `400` | `INVALID_INPUT` | Malformed body, bad path template, unsafe path param, invalid callback URL. |
| `400` | `INVALID_TENANT_OVERRIDE` | Platform admin sent an `X-Tenant-ID` that is not a UUID (§3). |
| `400` | `INVALID_BRAND_OVERRIDE` | Platform admin sent an `X-Brand-ID` that is not a UUID (§3). |
| `401` | `UNAUTHORIZED` | Missing/invalid token. |
| `403` | `INSUFFICIENT_SCOPE` | Caller lacks the scope for this route. |
| `403` | `NOT_CERTIFIED` | Operation is not `CERTIFIED`, or has been `REVOKED`. |
| `404` | `NOT_FOUND` | No such connector / operation / subscription / DLQ record. |
| `404` | `OPERATION_NOT_REGISTERED` | Not in the capability matrix for this connector. |
| `400` | `MISSING_IDEMPOTENCY_KEY` | A route that requires `Idempotency-Key` was called without one. |
| `409` | `IDEMPOTENCY_IN_PROGRESS` | The first request with this key has not finished. |
| `409` | `IDEMPOTENCY_OUTCOME_UNKNOWN` | The first request with this key never finished and may have taken effect. Check its effect before retrying with a new key. |
| `422` | `IDEMPOTENCY_KEY_REUSED` | The key was first used for a different request. |
| `409` | `CONNECTOR_NOT_INVOCABLE` | Connector is not ACTIVE, has no `base_url`, or is `OAUTH2_CLIENT_CREDENTIALS` with a non-`https` `base_url`. |
| `422` | `VALIDATION_ERROR` | Invalid transition or validation failure (e.g. unknown connector_type, missing vault path). |
| `429` | `RATE_LIMITED` | Refused by the connector's own `rate_limit_per_minute`, before dialling. |
| `500` | `INTERNAL_ERROR` | Unexpected fault (`retryable: true`). |
| `501` | `UNSUPPORTED_AUTH` | `MTLS`, or a token-based auth type whose token source is not configured — see §9. |
| `502` | `PROVIDER_UNREACHABLE` | Reached us fine; the upstream provider failed. |
| `503` | `PROVIDER_SUSPENDED` | Circuit breaker open or in-flight limit reached for this connector. Nothing was sent; retry later. |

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
| Inbound webhook gateway | `WEBHOOK_SECRET_ENC_KEY` (same key — it unseals endpoint verification secrets) | `POST /v1/webhooks/inbound/{connection_id}` answers `503 MISCONFIGURED` naming the variable. It never falls back to accepting unverified traffic. |

Startup logs a warning naming the missing variable, so a disabled subsystem is
visible rather than silent. A *bad* value is still fatal at boot — that is
misconfiguration, not absent configuration.

---

## 9. Known limitations

Stated plainly so nobody discovers them in production:

- **`MTLS` connectors return `501`.** mTLS needs a per-connector TLS client
  rather than the shared pool. `API_KEY`, `HMAC`, `JWT_PASSWORD_GRANT` and
  `OAUTH2_CLIENT_CREDENTIALS` are complete. Failing loudly beats a half
  implementation that passes a smoke test and breaks under load.
- **The `https` base_url rule covers OAuth2 only.** `API_KEY`, `HMAC` and
  `JWT_PASSWORD_GRANT` connectors keep today's behaviour and will send their
  credential to an `http` `base_url` if one is registered.
- **OAuth2 token caches are per process.** Each replica requests its own token
  for a connector, so a token endpoint sees up to *N* requests per token
  lifetime with *N* replicas.
- **OAuth2 follows RFC 6749 only.** A provider whose token endpoint departs from
  it (`grant_type` in the query string, camelCase `accessToken`/`expiresIn`, a
  token host other than the API host) is refused, not guessed at, until its
  actual behaviour is confirmed against its sandbox.
- **Fixed broadband (BT Wholesale) serves reads only in this deployment.** The
  adapter implements APIs 2-7 and 9, but only address search and line
  availability have a northbound HTTP route (`/v1/providers/broadband/*`), writes
  are not enabled (`WithBroadbandWrites`), no `SiteContactResolver` is wired, and
  qualification is refused until BT confirms its side effect. Open questions for BT:
  the camelCase token response in the HTML (the DOCX is followed); whether
  appointment search and qualification hold anything; whether API 7 needs the
  install address (the DOCX and HTML examples structure it differently, so none is
  sent); whether ADSL is valid for appointments (the DOCX API 6 example uses it,
  the HTML mapping omits it); what counts as an FTTC migration needing
  `DirectoryNumber`; whether API 7 reports `state` or `status`; the timestamp
  precision API 6 requires; whether BT accepts `Idempotency-Key` and
  `X-Correlation-ID`; BT's value for a business
  end user (only `Residential` is documented, so `BUSINESS` is refused); the
  synchronous error body shape; the `isTechonologyMarkersRequired` spelling (sent as
  documented); `districtCode` in address-search results (read if present, absent
  from the sample); and API 8 webhook registration, authentication and source
  addresses (the notification parser is not routed). No hint is returned for an
  OAuth2 credential on a `FIXED_BROADBAND` connector, including records stored before
  this correction whose hint came from `value` (`apigw-client-id`); stored records and
  Vault are left untouched. A new record's stored hint comes from the client secret; its
  fingerprint covers the client id, client secret and `value`, so rotating any of
  them changes it. `apigw-client-id` is sent only when stored under `value` with
  `header_name` exactly `apigw-client-id`, as onboarding writes it; a legacy alias
  (`api_key`, `secret`, `token`) or a missing header name fails closed.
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
- **The service-wide idempotency middleware replays only `2xx` responses.** A
  non-`2xx` answer is not recorded, so a retry with the same key runs again. That
  is harmless for the control-plane routes (a refused registration did nothing),
  and invoke closes the gap itself by claiming the key in the gateway (see
  Gateway). Recording non-`2xx` centrally would let other effectful routes do the
  same.

See [`seed/SEED.md`](seed/SEED.md) for fixed IDs and copy-paste curl examples.

## Permissions

A route that needs a permission answers `403 INSUFFICIENT_SCOPE` when the token's `roles` claim lacks it. Also: `POST /v1/connectors` needs `integration:connector:write`; `POST`/`PATCH`/`DELETE /v1/hub*` and rotate-secret need `integration:hub:write`; `POST /v1/dlq` needs `integration:dlq:write`. Reads of `/v1/hub` stay open to the tenant. A tenant admin (`role_tenant_admin`) or platform admin (a platform role **and** `platform_tenant: true`; a role name alone is not enough) passes every check, except that only a platform admin passes a `platform:` scope. A granted action pattern such as `integration:hub:*` also passes. Matching uses identity-tenancy's rules (exact, `*`, or `prefix:*` on `:` boundaries), so a role whose name merely mentions the domain does not.
