# partner-settlement — Frontend API Integration Guide

Owns partner economics: cost lines (wholesale, revenue share, commission, carrier,
ILD), settlement runs, and disputes (ZN-ADR Domain 11). For seeded data and bodies
see [`seed/SEED.md`](seed/SEED.md).

Invariants:
- **Auth via identity-tenancy.** Bearer JWT; tenant/brand from the token, never a
  header. `/health` is public.
- **Exact money (ZN-ADR-011).** All `*_minor_units` are integer minor units +
  ISO 4217 currency, never floats.
- **Class A cost lines are append-only.** Corrections are reversal rows
  (`POST /{id}/reverse`), never edits — the chain stays auditable.
- **State machines.** Runs and disputes have strict lifecycles; illegal
  transitions return 409/422.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8086` |
| Token issuer | identity-tenancy `http://localhost:8080` |
| gRPC `:50063` | Internal only (proto registration pending). |

## 2. Configuration

Env vars read by `internal/config/config.go` (plus `IDENTITY_JWKS_URL`
consumers in `internal/delivery/http/jwt.go`). See `.env.example` for a full
copyable template.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `HTTP_ADDR` | No | `:8086` | REST gateway listen address |
| `GRPC_ADDR` | No | `:50063` | Internal gRPC listen address (proto registration pending) |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list |
| `POSTGRES_DSN` | **Yes** | *(none — fails closed at boot)* | Database connection string; must not be `sslmode=disable` unless `ALLOW_INSECURE_DB=true` |
| `ALLOW_INSECURE_DB` | No | `false` | Local-dev-only opt-in to permit `sslmode=disable` |
| `REDIS_ADDR` | No | `localhost:6379` | Redis cache address |
| `REDIS_PASSWORD` | No | *(empty)* | Redis auth password |
| `KAFKA_BROKERS` | No | `localhost:9092` | Comma-separated Kafka brokers for the transactional outbox relay |
| `IDENTITY_JWKS_URL` | No* | *(empty)* | identity-tenancy JWKS endpoint to verify RS256 JWTs; if empty, requires `ALLOW_DEV_JWT=true` or boot fails closed |
| `JWT_EXPECTED_ISSUER` | No | *(empty = skip check)* | Optional JWT `iss` claim validation |
| `JWT_EXPECTED_AUDIENCE` | No | *(empty = skip check)* | Optional JWT `aud` claim validation |
| `ALLOW_DEV_JWT` | No | `false` | Local-dev-only opt-in to self-mint/self-trust a JWT signing key when `IDENTITY_JWKS_URL` is unset |
| `EVIDENCE_LEDGER_URL` | No | `http://evidence-ledger:8080` | Evidence Ledger (Domain 13) base URL |
| `EVIDENCE_LEDGER_GRPC_ADDR` | Yes, for any write | empty | Evidence Ledger gRPC address (`evidence-ledger:50056`). Every settlement action is recorded there before it is done. Unset, the service still starts but every write is refused with 503 `EVIDENCE_UNAVAILABLE` |
| `JURISDICTION_POLICY_URL` | No | `http://jurisdiction-policy:8090` | Jurisdiction & Tax Engine (Domain 10) base URL |
| `IDEMPOTENCY_STORE_TYPE` | No | `postgres` | Backing store for idempotency-key fingerprint/response cache |

\* `IDENTITY_JWKS_URL` has no default value but the service will still boot
without it if `ALLOW_DEV_JWT=true`; otherwise startup fails closed.

## 3. Auth — federated

Verifies RS256 JWTs against identity-tenancy's JWKS (`IDENTITY_JWKS_URL` on the
backend). Mint a dev token:

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → Bearer against :8086
```
Tenant is bound to the token. **No `X-Tenant-Id` header.**

## 4. Error envelope

```json
{ "code": "INVALID_INPUT", "message": "...", "retryable": false }
```

| HTTP | Meaning |
|---|---|
| 400 `INVALID_INPUT` | Bad/missing field, malformed JSON, missing required query param |
| 401 `UNAUTHORIZED` | Token missing/expired/invalid |
| 404 | Resource doesn't exist |
| 409 / 422 | Illegal lifecycle transition / already-performed action |
| 500 `INTERNAL_ERROR` | Transient (`retryable:true`) |
| 503 `EVIDENCE_UNAVAILABLE` | The Evidence Ledger could not record the action, so it was not done (`retryable:true`). Retrying the same action is safe |

## 5. Money & corrections

```js
const dollars = costLine.cost_amount_minor_units / 100;   // 1250000 → 12500.00
```
To correct a cost line, call `POST /v1/partner-cost-lines/{id}/reverse` — it writes
a **reversal row** referencing the original. Never expect an in-place edit.

## 6. State machines (why you get 409/422)

- **Settlement run:** actions are `close`, `generate-statement`, `approve`,
  `initiate-payment`, `settle`, `dispute`, `adjustment-pending` (7 lifecycle
  actions — see §7 for the full endpoint matrix).
- **Dispute:** `OPEN → UNDER_INVESTIGATION → RESOLVED / REJECTED / ESCALATED`.
  Actions: `investigate`, `resolve`, `reject`, `escalate`.

## 7. Endpoint matrix

All routes require `Authorization: Bearer <token>` except `GET /health`. Tenant
and brand come from the JWT — **no `X-Tenant-Id` header** on any route. For
seeded example bodies see [`seed/SEED.md`](seed/SEED.md) §4.

| Method & Path | Bearer? | Body | Success |
|---|:---:|---|---|
| `GET /health` | – | – | 200 |
| `POST /v1/partner-cost-lines` | Yes | `{partner_id, partner_name, rated_charge_id, settlement_type, cost_amount_minor_units, revenue_amount_minor_units?, share_percentage?, currency_code, rounding_policy_id?, settlement_period, fx_rate_id?, fx_rate_source?, fx_rate_timestamp?, policy_version_id?}` | 201 cost line |
| `GET /v1/partner-cost-lines` | Yes | query `partner_id?,settlement_type?,status?,cursor?,page_size?` | 200 `{data:[…], next_cursor}` |
| `GET /v1/partner-cost-lines/sum-by-partner` | Yes | query `partner_id` (**required**), `currency_code?` | 200 `{partner_id, total_cost_minor_units, currency_code}` |
| `GET /v1/partner-cost-lines/sum-by-type` | Yes | query `currency_code?` | 200 `{sums_by_type, currency_code}` |
| `GET /v1/partner-cost-lines/{id}` | Yes | – | 200 cost line |
| `POST /v1/partner-cost-lines/{id}/reverse` | Yes | `{reason}` | 201 reversal cost line |
| `POST /v1/settlement-runs` | Yes | `{partner_id, partner_name, currency_code, period_start, period_end}` | 201 settlement run |
| `GET /v1/settlement-runs` | Yes | query `partner_id?,status?,cursor?,page_size?` | 200 `{data:[…], next_cursor}` |
| `GET /v1/settlement-runs/dashboard` | Yes | – | 200 `{status_counts}` |
| `GET /v1/settlement-runs/{id}` | Yes | – | 200 settlement run |
| `POST /v1/settlement-runs/{id}/close` | Yes | no body: totals are summed from the run's cost lines (partner, currency, `recorded_at` within the period; reversals cancel). No net settlement is set: it stays `null` until Finance approves the settlement terms (ZN-PC-004 C04-07B). The run shows `gross_margin_minor_units` (revenue minus cost), which is not the partner payable. A body with fields is refused (400). A run across two currencies is refused (422 `FX_SOURCE_MISSING`) until an FX rate source exists | 200 `{status:"CLOSED"}` |
| `POST /v1/settlement-runs/{id}/generate-statement` | Yes | `{statement_ref}` | 200 `{status:"STATEMENT_GENERATED"}` |
| `POST /v1/settlement-runs/{id}/approve` | Yes | — (approver is the caller; must be a person) | 200 `{status:"APPROVED"}` |
| `POST /v1/settlement-runs/{id}/initiate-payment` | Yes | — | 200 `{status:"PAYMENT_INITIATED"}`. Refused with 422 `SETTLEMENT_TERMS_NOT_APPROVED` while `net_settlement_minor_units` is `null` |
| `POST /v1/settlement-runs/{id}/settle` | Yes | — | 200 `{status:"SETTLED"}` |
| `POST /v1/settlement-runs/{id}/dispute` | Yes | `{reason}` | 200 `{status:"DISPUTED"}` |
| `POST /v1/settlement-runs/{id}/adjustment-pending` | Yes | — | 200 `{status:"ADJUSTMENT_PENDING"}` |
| `GET /v1/settlement-runs/{id}/disputes` | Yes | query `page_size?` | 200 `{data:[…]}` |
| `POST /v1/settlement-disputes` | Yes | `{run_id, partner_id, reason}` | 201 dispute |
| `GET /v1/settlement-disputes` | Yes | query `status?,cursor?,page_size?` | 200 `{data:[…], next_cursor}` |
| `GET /v1/settlement-disputes/dashboard` | Yes | – | 200 `{status_counts}` |
| `GET /v1/settlement-disputes/{id}` | Yes | – | 200 dispute |
| `POST /v1/settlement-disputes/{id}/investigate` | Yes | `{assigned_to}` | 200 `{status:"UNDER_INVESTIGATION"}` |
| `POST /v1/settlement-disputes/{id}/resolve` | Yes | `{resolution_notes, adjustment_amount_minor_units?, currency_code?}` | 200 `{status:"RESOLVED"}` |
| `POST /v1/settlement-disputes/{id}/reject` | Yes | `{resolution_notes}` | 200 `{status:"REJECTED"}` |
| `POST /v1/settlement-disputes/{id}/escalate` | Yes | — | 200 `{status:"ESCALATED"}` |

**27 routes total**: 1 health + 6 cost-line + 12 settlement-run (including
**7 lifecycle actions**: `close`, `generate-statement`, `approve`,
`initiate-payment`, `settle`, `dispute`, `adjustment-pending`) + 8
settlement-dispute (including 4 lifecycle actions: `investigate`, `resolve`,
`reject`, `escalate`).

## 8. Gotchas

1. **No `X-Tenant-Id` header** — tenant is bound to the JWT.
2. **`sum-by-partner` requires `?partner_id=`** — omitting it returns 400.
3. **Money is integer minor units** — never a decimal.
4. **Cost lines can't be edited** — reverse them; a reversed line returns 409 on
   a second reverse.
5. **Lifecycle actions are order-sensitive** — a SETTLED run rejects further
   transitions (409/422).
6. **Every action is evidenced** — creating, closing, generating a statement,
   approving, paying, settling, disputing or marking a run for adjustment, and
   recording or reversing a cost line, and opening, investigating, escalating,
   resolving or rejecting a dispute, each write one Evidence Ledger record.
   Its id is on the row (`evidence_id`, the latest action's) and on the event.
   Find them with `GET /v1/evidence?aggregate_type=SettlementRun&aggregate_id=<run id>`
   (or `PartnerCostLine`, `SettlementDispute`) on evidence-ledger.

## 9. Smoke-test

```bash
cd services/partner-settlement
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed
bash ./scripts/smoke_test.sh
```

## Actor fields

`created_by`, `updated_by` and `approved_by` are recorded from the authenticated caller (the token's `sub`). The same fields in a request body are ignored, and a token without a subject is refused with `401`. Approving a settlement run also needs a person: a token with `identity_type: Machine` gets `403 HUMAN_APPROVAL_REQUIRED`.
