# evidence-ledger — Frontend & Service Integration Guide

Everything integration teams need to call the Evidence Ledger service.
For seeded test data and copy-paste curl examples, see [`seed/SEED.md`](seed/SEED.md).

The Evidence Ledger is a **WORM append-only cryptographic chain ledger** (Domain 14,
ZN-ADR-012). Every producing service (billing-invoice, payments, kyc, …) appends an
evidence record **before** writing its outbox event and stores the returned
`evidence_id` on its aggregate for tamper-proof audit.

Invariants callers must respect:

- **Immutability.** Records are write-once. No update or delete endpoints exist; the
  immutability trigger on the DB enforces this at the storage layer.
- **Exact money (ZN-ADR-011).** Any monetary values inside `payload` must be integer
  minor units — never floats.
- **Tenant from the token.** `tenant_id`/`brand_id` are extracted from the JWT
  (`Authorization: Bearer <token>`) — never passed in the request body or a header.
- **Ownership boundary.** This service stores evidence; it does not produce business
  events, drive workflows, or own retry/outbox logic.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8093` |
| Token issuer (identity-tenancy) | `http://localhost:8080` |
| Protocol (REST) | JSON over HTTP/1.1 |
| gRPC addr | `:50056` — **Internal service-to-service only. Do NOT call from browsers.** |
| gRPC codec | `application/grpc+json` (JSON-encoded, no proto compiler needed) |

---

## 2. Configuration (environment variables)

See [`.env.example`](.env.example) for a copy-pasteable template (never commit a
real `.env`). Loaded by `internal/config/config.go` unless noted otherwise.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `HTTP_ADDR` | No | `:8093` | REST gateway listen address. |
| `GRPC_ADDR` | No | `:50056` | Internal gRPC listen address (service-to-service only). |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list for the HTTP gateway. |
| `POSTGRES_DSN` | **Yes** | — | Evidence ledger's own Postgres DSN. No insecure default — boot fails closed (`config.Validate()`) if unset. |
| `ALLOW_INSECURE_DB` | No | `false` | Set `true` only for local dev to allow `sslmode=disable` on `POSTGRES_DSN`. Must be `false` in every real environment. |
| `EVIDENCE_SIGNING_KEY_PATH` | Prod: yes | empty | Path to the RSA private key PEM used to sign each evidence record's hash-chain link (RSA-PSS-SHA256). **P0-6.** |
| `EVIDENCE_TRUSTED_KEYS_DIR` | No | empty | Directory of rotated-out public-key PEMs so records signed by a previous key still verify after rotation. **P0-6.** |
| `EVIDENCE_ALLOW_EPHEMERAL_KEY` | No | `false` | Allows a throwaway in-memory signing key when `EVIDENCE_SIGNING_KEY_PATH` is empty. Dev/CI only; fails closed otherwise. Refused at startup when `APP_ENV` is `production`/`prod`. **P0-6.** |
| `APP_ENV` | Yes in prod | empty | Set to `production` in production. The service then refuses to start unless `EVIDENCE_SIGNING_KEY_PATH` is set and `EVIDENCE_ALLOW_EPHEMERAL_KEY` is not `true` (backend #148). |
| `IDENTITY_JWKS_URL` | No | empty | identity-tenancy JWKS endpoint used to verify RS256 JWTs. Empty ⇒ dev mode (see below). |
| `ALLOW_DEV_JWT` | No | `false` | Required explicit opt-in to run with `IDENTITY_JWKS_URL` unset (self-minted dev tokens). Never `true` in production. |
| `KAFKA_BROKERS` | No | empty | Comma-separated broker list. Optional — Kafka health check is skipped entirely when empty. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No | empty | OTLP HTTP trace collector endpoint. Empty uses a local stdout exporter (dev only). |
| `BASE_URL` | No | `http://localhost:8093` | Read by `seed/main.go` only (not the server) — base URL the seed script targets. |

---

## 3. Headers & Auth — RS256 JWT, tenant always from the token

evidence-ledger **verifies** RS256 JWTs issued by identity-tenancy against its
JWKS endpoint (`IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`).

Obtain a token from identity-tenancy (this service does not mint tokens):

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}' \
  | jq .access_token
```

| Header | When | Format |
|---|---|---|
| `Authorization: Bearer <token>` | Every route except `GET /health` | RS256 JWT from identity-tenancy |
| `X-Correlation-ID: <uuid>` | Optional — echoed back in error responses | UUID v4 |

Missing / invalid token → `401`. The `tenant_id` and `brand_id` fields are read
exclusively from the JWT claims — passing them in request bodies is ignored for
authenticated routes.

---

## 4. Cryptographic chain (ZN-ADR-012)

Each evidence record is linked to the previous one via a SHA-256 hash chain:

```
payload_hash     = SHA-256(payload_json_text)
signing_input    = payload_hash | previous_hash | chain_sequence
chain_signature  = HMAC-SHA256(signing_key, signing_input)
```

- **Genesis hash** — the very first record uses 64 hex zeros as `previous_hash`.
- **Chain sequence** — monotonically increasing integer (gaps are allowed; PostgreSQL
  sequences are non-transactional).
- **Verify endpoint** — returns `verified` and a `result`. Only `TAMPERED` and
  `CHAIN_BREAK` mean a record or the chain was changed. `SIGNATURE_INVALID` means
  the signature does not match. `SIGNING_KEY_UNAVAILABLE` means the key that
  signed the record is not loaded (an ephemeral key lost on restart, or a
  rotated-out key missing from `EVIDENCE_TRUSTED_KEYS_DIR`): the record cannot
  be checked, which is not evidence of tampering. The verification log stores
  that case as `SIGNATURE_INVALID` with the reason in its detail.

---

## 5. Endpoints

All `/v1/evidence*` routes require `Authorization: Bearer <token>`.

### Health
| Method & Path | Auth | Body | Success |
|---|---|---|---|
| `GET /health` | None | — | `200 {"service":"evidence-ledger","status":"healthy"}` |

### Dev token (dev mode only)
| Method & Path | Auth | Body | Success |
|---|---|---|---|

### Evidence records
| Method & Path | Auth | Body / Query | Success |
|---|---|---|---|
| `POST /v1/evidence` | Bearer | See append body below | `201` AppendResponse |
| `GET /v1/evidence/{id}` | Bearer | — | `200` Record · `404` |
| `GET /v1/evidence?aggregate_type=X&aggregate_id=Y` | Bearer | Both params required | `200 {items:[]}` |
| `GET /v1/evidence/{id}/verify` | Bearer | — | `200` VerifyResult |
| `GET /v1/evidence/verify-range?from=N&to=M` | Bearer | Sequence numbers | `200` VerifyResult |

#### Append request body

```json
{
  "aggregate_type":        "Invoice",
  "aggregate_id":          "30000000-0000-0000-0000-000000000001",
  "producer_service":      "billing-invoice",
  "event_id":              "5f1c2d3e-9a4b-5c6d-8e7f-0a1b2c3d4e5f",
  "occurred_at":           "2026-06-19T00:00:00Z",
  "jurisdiction_code":     "US-CA",
  "data_residency_region": "us-east-1",
  "policy_version_id":     "v1.0",
  "correlation_id":        "uuid-from-upstream",
  "causation_id":          "uuid-of-triggering-event",
  "payload": {
    "action":   "INVOICE_ISSUED",
    "amount":   55000,
    "currency": "USD"
  }
}
```

> `tenant_id` and `brand_id` are **not** in the body — they come from the JWT.

#### Append response (201)

```json
{
  "evidence_id":    "58802f94-2217-4081-8b74-7b99f1fd43c2",
  "chain_sequence": 7,
  "payload_hash":   "794ab37cedad31ea...",
  "recorded_at":    "2026-06-19T07:38:00Z"
}
```

Store `evidence_id` on your aggregate before writing the outbox event.

#### Idempotent append with `event_id` (schema 000003)

`event_id` is optional and, when sent, must be a UUID. It makes the append
idempotent per `(tenant, producer_service, event_id)`:

- The same `event_id` with the same `aggregate_type`, `aggregate_id` and
  payload returns the **existing** record (same `evidence_id`,
  `chain_sequence`, `payload_hash`); nothing new is appended to the chain.
- The same `event_id` for a different aggregate or a different payload is
  refused with `409 EVENT_ID_CONFLICT` (gRPC `ALREADY_EXISTS`).
- Without `event_id` every append creates a new record, as before.

Use it when your own commit can fail after the ledger has answered: derive the
`event_id` deterministically from the fact being evidenced, and a retry gets
the record it already has instead of a duplicate. order-management-provisioning
does this for manual fulfilment completion. The unique index
`uq_evidence_producer_event` enforces it under concurrent retries.

#### Verify single record response (200)

```json
{
  "evidence_id":    "58802f94-2217-4081-8b74-7b99f1fd43c2",
  "chain_sequence": 7,
  "verified":       true,
  "result":         "VALID",
  "verified_at":    "2026-12-24T10:00:00Z"
}
```

`result` is one of `VALID`, `TAMPERED`, `CHAIN_BREAK`, `SIGNATURE_INVALID`,
`SIGNING_KEY_UNAVAILABLE`. `verify-range` returns the same shape for the first
failing record, or the last record when the range is valid.

---

## 6. gRPC (service-to-service only)

Port `:50056`, service `zoikonex.evidence.v1.EvidenceService`, JSON codec
(`content-type: application/grpc+json`). Two unary RPCs:

| RPC | Request fields | Response fields |
|---|---|---|
| `Append` | Same fields as HTTP body + `tenant_id`, `brand_id` | `evidence_id`, `chain_sequence`, `payload_hash`, `recorded_at` |
| `Verify` | `tenant_id`, `evidence_id` | `valid`, `hash_valid`, `chain_valid`, `signature_valid`, `failure_reason` |

For HTTP callers, gRPC is irrelevant — use the REST endpoints above.

gRPC clients must send JSON, not protobuf: dial with
`grpc.WithDefaultCallOptions(grpc.ForceCodec(<a codec named "json">))`.
`packages/platform/evidenceclient` uses hand-written message structs, so with
grpc's default proto codec every call fails before it is sent ("want
proto.Message"). order-management-provisioning's `internal/evidence.Dial` sets
the codec.

---

## 7. Error handling

```json
{
  "code":           "INVALID_INPUT",
  "message":        "aggregate_type is required",
  "details":        {},
  "correlation_id": "1083f17f-6b91-49a2-b5f2-0849568382bc",
  "retryable":      false
}
```

| HTTP | `code` | Meaning |
|---|---|---|
| `400` | `INVALID_INPUT` | Missing required field or invalid query params. |
| `401` | `UNAUTHORIZED` | Missing, expired, or invalid Bearer token. |
| `404` | `NOT_FOUND` | No evidence record found for this tenant + ID. |
| `409` | `EVENT_ID_CONFLICT` | `event_id` already recorded by this producer for a different aggregate or payload. |
| `500` | `INTERNAL_ERROR` | Unexpected fault (`retryable: true`). |

---

## 8. Quick verification

```bash
# Start the service (dev mode — no identity-tenancy needed)
POSTGRES_DSN="postgresql://postgres:zoikonex_dev_secret@localhost:5432/zoikonex?sslmode=disable" \
  go run ./cmd/server

# Run the full smoke test (18 checks)
bash ./scripts/smoke_test.sh
```

See [`seed/SEED.md`](seed/SEED.md) for seeded test IDs and additional curl examples.

## Permissions

A route that needs a permission answers `403 FORBIDDEN` when the token's `roles` claim lacks it. `POST /v1/evidence` needs `evidence:write`. Reads need only a valid token for the tenant. Services append evidence over gRPC, not this route. A tenant admin (`role_tenant_admin`) or platform admin passes every check. A granted action pattern such as `evidence:*` also passes. Matching uses identity-tenancy's rules (exact, `*`, or `prefix:*` on `:` boundaries), so a role whose name merely mentions the domain does not.
