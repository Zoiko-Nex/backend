# dunning-collections-disputes — Frontend API Integration Guide

Everything the frontend needs to integrate with the dunning-collections-disputes
service (ZoikoNex **Domain 15**). For seeded test data, run `go run ./seed`.

This service owns two **Class A** truths — **Dunning Cases** and **Disputes** —
plus a dispute **Evidence Pack**. Platform invariants the frontend must respect:

- **ZN-ADR-011 — Exact money.** All amounts are **integer minor units + currency
  code**, never floats. `150000` + `USD` = `$1,500.00`.
- **ZN-ADR auth — Tenant from the token.** `tenant_id`/`brand_id` come from the
  JWT, never from a header or body. (The previous header-trust path was removed —
  it was a tenant-isolation hole.)
- **Class A append-only.** Cases and disputes are never edited or deleted; they
  move through a state machine and reach a terminal state (RESOLVED / WRITTEN_OFF
  / CLOSED). Illegal transitions return `422 INVALID_TRANSITION`.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8095` |
| Token issuer (identity-tenancy) | `http://localhost:8080` |
| Protocol | JSON over HTTP/1.1 |

> The frontend talks **only** to the REST gateway on `:8095`.

---

## 2. Auth — federated, no login endpoint here

dunning does **not** authenticate users. It **verifies** RS256 JWTs issued by
identity-tenancy against that service's JWKS
(`IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`, configured on the
backend). Flow:

```
  identity-tenancy: POST /v1/sessions (email+pwd)  → access_token
                    POST /oauth/v1/token (machine)  → access_token
                         │  Authorization: Bearer <access_token>
                         ▼
  dunning:          tenant/brand read from token claims; dunning scope enforced
```

| Header | When | Format |
|---|---|---|
| `Authorization: Bearer <token>` | Every route except `/health`, `/oauth/v1/jwks` | JWT from identity-tenancy |
| `X-Correlation-ID: <uuid>` | Optional | Echoed back; auto-generated if omitted. **Log it.** |

Authorization requires the `dunning` scope (or a tenant/platform-admin role).
Missing token → `401 UNAUTHORIZED`; insufficient scope → `403`.

---

## 3. Error envelope

Every error shares one shape:

```json
{ "code": "INVALID_TRANSITION", "message": "...", "details": {},
  "correlation_id": "…", "retryable": false }
```

| HTTP | `code` | Meaning |
|---|---|---|
| 400 | `INVALID_INPUT` | Malformed body / missing required field |
| 401 | `UNAUTHORIZED` | Missing/invalid token |
| 403 | `UNAUTHORIZED` | Token lacks the `dunning` scope |
| 404 | `NOT_FOUND` | Case/dispute not found |
| 422 | `INVALID_TRANSITION` | State machine rejected the action |
| 422 | `RETRY_LIMIT_REACHED` | Payment retry cap hit |
| 500 | `INTERNAL_ERROR` | Server fault (`retryable: true`) |

---

## 4. Dunning Cases

Lifecycle: `PENDING → GRACE_PERIOD → WARNING → FINAL_NOTICE → RESTRICTED →
SUSPENDED → COLLECTIONS → RESOLVED | WRITTEN_OFF`.

| Method | Path | Purpose |
|---|---|---|
| POST | `/v1/dunning-cases` | Open a case for an overdue invoice |
| GET | `/v1/dunning-cases` | List (filters: `status`, `invoice_id`, `limit`, `offset`) |
| GET | `/v1/dunning-cases/{id}` | Fetch one |
| POST | `/v1/dunning-cases/{id}/grace-period` | Start grace period |
| POST | `/v1/dunning-cases/{id}/warning` | Issue warning notice |
| POST | `/v1/dunning-cases/{id}/final-notice` | Send final notice |
| POST | `/v1/dunning-cases/{id}/restrict` | Restrict service |
| POST | `/v1/dunning-cases/{id}/suspend` | Suspend service |
| POST | `/v1/dunning-cases/{id}/retry-payment` | Re-attempt collection |
| POST | `/v1/dunning-cases/{id}/collections` | Hand to collections agency |
| POST | `/v1/dunning-cases/{id}/resolve` | Resolve (paid/settled) |
| POST | `/v1/dunning-cases/{id}/write-off` | Write off (terminal) |

**Open a case**
```http
POST /v1/dunning-cases
Authorization: Bearer <token>

{ "invoice_id": "in0…", "customer_id": "cc0…", "account_id": "ac0…",
  "jurisdiction_code": "US-CA", "overdue_amount_minor_units": 150000,
  "currency_code": "USD", "created_by": "agent@brand" }
→ 201 { "dunning_case_id": "…", "status": "PENDING", … }
```

Transition bodies take `{ "updated_by": "<actor>" }`.

---

## 5. Disputes

Lifecycle: `OPEN → INVESTIGATING → (RESOLVED_IN_FAVOUR | RESOLVED_AGAINST |
PARTIALLY_ADJUSTED | WRITTEN_OFF) → CLOSED`.

| Method | Path | Purpose |
|---|---|---|
| POST | `/v1/disputes` | Open a dispute |
| GET | `/v1/disputes` | List (filters: `status`, `invoice_id`, `limit`, `offset`) |
| GET | `/v1/disputes/{id}` | Fetch one |
| POST | `/v1/disputes/{id}/investigate` | Begin investigation (`assigned_to`) |
| POST | `/v1/disputes/{id}/resolve-in-favour` | Resolve for the customer (`evidence_id`) |
| POST | `/v1/disputes/{id}/resolve-against` | Resolve against the customer |
| POST | `/v1/disputes/{id}/partially-adjust` | Partial adjustment (`adjusted_amount_minor_units`) |
| POST | `/v1/disputes/{id}/write-off` | Write off the disputed amount |
| POST | `/v1/disputes/{id}/close` | Close (terminal) |

**Open a dispute**
```http
POST /v1/disputes
{ "invoice_id": "in0…", "customer_id": "cc0…",
  "dispute_reason": "INCORRECT_AMOUNT",
  "description": "Overage charges contested",
  "disputed_amount_minor_units": 120000, "currency_code": "USD",
  "created_by": "agent@brand" }
→ 201 { "dispute_id": "…", "status": "OPEN", … }
```

`dispute_reason ∈ {INCORRECT_AMOUNT, SERVICE_NOT_RECEIVED, ALREADY_PAID,
UNAUTHORIZED_CHARGE, OTHER}`.

---

## 6. Dispute Evidence Pack

| Method | Path | Purpose |
|---|---|---|
| POST | `/v1/disputes/{id}/evidence` | Attach an evidence item |
| GET | `/v1/disputes/{id}/evidence` | List evidence items |

```http
POST /v1/disputes/{id}/evidence
{ "evidence_type": "CUSTOMER_STATEMENT", "description": "…",
  "file_ref": "s3://evidence/…", "added_by": "agent@brand" }
→ 201
```

---

## 7. Events emitted (transactional outbox)

Each state change writes an event in the same DB transaction (P0-4), drained by
the outbox relay. Names: `dunning.case.opened.v1`, `dunning.case.notice_issued.v1`,
`dunning.case.escalated.v1`, `dunning.case.collections.v1`,
`dunning.case.resolved.v1`, `dunning.case.written_off.v1`,
`dunning.dispute.opened.v1`, `dunning.dispute.investigating.v1`,
`dunning.dispute.resolved_in_favour.v1`, `dunning.dispute.resolved_against.v1`,
`dunning.dispute.partially_adjusted.v1`, `dunning.dispute.closed.v1`.

---

## 8. Quick start

```bash
# 1. start identity-tenancy (token issuer)        :8080
# 2. apply migrations + seed
cd services/dunning-collections-disputes && go run ./seed
# 3. run with federation auth
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server
# 4. smoke test
IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
```
