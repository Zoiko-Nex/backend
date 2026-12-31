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

## 2. Configuration (backend environment variables)

Not needed by the frontend at runtime, but useful for standing up a local
backend to integrate against. See `.env.example` for the full template.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `DATABASE_URL` | Yes* | — | Postgres DSN. *Either this or `POSTGRES_DSN` must be set. |
| `POSTGRES_DSN` | Yes* | — | Fallback name for the Postgres DSN if `DATABASE_URL` is unset. |
| `ALLOW_INSECURE_DB` | No | `false` | Must be `true` to allow `sslmode=disable`; otherwise boot fails closed on plaintext DB connections. |
| `HTTP_ADDR` | No | `:8095` | REST gateway listen address. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `IDENTITY_JWKS_URL` | No | — | identity-tenancy JWKS endpoint for verifying RS256 tokens. If unset, requires `ALLOW_DEV_JWT=true` to boot. |
| `JWT_EXPECTED_ISSUER` | No | — | Optional strict validation of the JWT `iss` claim. |
| `JWT_EXPECTED_AUDIENCE` | No | — | Optional strict validation of the JWT `aud` claim. |
| `ALLOW_DEV_JWT` | No | `false` | Enables a self-signed dev JWT fallback when `IDENTITY_JWKS_URL` is empty. Local dev only — bypasses real token verification. |
| `KAFKA_BROKERS` | No | — | Comma-separated broker list for the transactional outbox relay (P0-4). |
| `KAFKA_OUTBOX_POLL_INTERVAL` | No | `5s` | Outbox relay poll interval (Go duration string). |
| `BILLING_URL` / `FRAUD_RISK_URL` / `CUSTOMER_ACCOUNT_URL` | No | the compose service names | Asked by the missed-payment schedule. |
| `IDENTITY_TOKEN_URL` | For the schedule | — | identity-tenancy `POST /oauth/v1/token`, for this service's own account. |
| `DUNNING_CLIENT_ID` / `DUNNING_CLIENT_SECRET` | For the schedule | — | The service account of section 8, step 1. Never commit the secret. |
| `EVIDENCE_LEDGER_GRPC_ADDR` | For the schedule | — | Evidence Ledger address (`evidence-ledger:50056`). |
| `REDIS_URL` | No | — | Redis connection string. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No | — | OTLP/HTTP collector endpoint; falls back to a stdout trace exporter when unset. |
| `LOG_LEVEL` | No | `info` | Log verbosity. |
| `SERVICE_NAME` | No | `dunning-collections-disputes` | Logical service name used in config/log tagging. |

---

## 3. Auth — federated, no login endpoint here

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

**Customers' records (closure item 12).** Reading dunning cases, missed payments, disputes and their evidence also needs the permission `customer:record:back-office`; tenant admins have it, and a service's own token passes. Everyone else gets 403 `IDENTITY_CHECK_NEEDED`: support staff check the customer's identity and use the customer page (customer-account). Every view by a person is logged as `customer.records.viewed`.

## 4. Error envelope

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

## 5. Dunning Cases

Lifecycle: `PENDING → GRACE_PERIOD → WARNING → FINAL_NOTICE → RESTRICTED →
SUSPENDED → COLLECTIONS → RESOLVED | WRITTEN_OFF`.

| Method | Path | Purpose |
|---|---|---|
| POST | `/v1/dunning-cases` | Open a case for an overdue invoice. Refused (422 `JURISDICTION_POLICY_MISSING`) when the jurisdiction has no dunning policy |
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
  "currency_code": "USD" }
→ 201 { "dunning_case_id": "…", "status": "PENDING", … }
```

Transition bodies need no actor field: `updated_by` is the authenticated caller (the token's `sub`). A body `updated_by` is ignored.

---

## 6. Disputes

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
  "disputed_amount_minor_units": 120000, "currency_code": "USD" }
→ 201 { "dispute_id": "…", "status": "OPEN", … }
```

`dispute_reason ∈ {INCORRECT_AMOUNT, SERVICE_NOT_RECEIVED, ALREADY_PAID,
UNAUTHORIZED_CHARGE, OTHER}`.

`POST /v1/open-dispute-checks` `{invoice_id}` answers `{open}`: whether the bill has a
dispute that is `OPEN` or `INVESTIGATING`. **Service only**: scope
`platform:dunning:dispute-check`, tenant in `X-Tenant-ID`. Billing asks before every refund.

---

## 7. Dispute Evidence Pack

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

## 8. Missed payments

The service follows every unpaid monthly bill by itself, once an hour. Default
schedule: warn the customer on day 1, try the payment again on days 1, 3 and 5, suspend
on day 7, cancel on day 30. A tenant may set its own days per brand. A change applies to bills missed later.

- **Day 0** is the latest of the day the bill was issued, its due date and the day the
  schedule was switched on, in the brand's time zone. Switching it on never makes an
  old bill due for suspension at once.
- **Retries are recorded as `NOT_MADE`.** Payments cannot charge a card yet, so no
  charge is attempted and none is claimed.
- **No warning, no suspension.** The customer is emailed the date the line may be
  suspended, in the brand's approved wording (customer-account, "Messages to customers").
  The time between the warning day and the suspend day always counts from the real warning:
  one sent three days late moves the suspension three days. `warning` on the bill shows
  how it stands; `ACCEPTED` means the mail server took it, not that it arrived.
- **When no email can reach the customer** (`warning.reason` such as `NO_VERIFIED_EMAIL`),
  warn them another way and record it with `POST /v1/missed-payments/{id}/warning`.
- After a dispute or review the customer is warned again with a new date.
- The customer is also told when the line is suspended, restored or cancelled, within the
  hour. A message that cannot go within 48 hours is dropped; `notice` on the step shows it.
- **Suspend, cancel and restore are done by a person at the carrier.** They appear as
  steps with status `TO_DO`. `start` checks the bill and the holds again, right before
  the person acts; `finish` records the carrier's reference. Billing then suspends,
  resumes or cancels the plans from the event.
- **Late fee.** From the day after the warning, billing is asked once a day whether the
  tenant charges one ("Fees" in billing's guide). Every fee is off until a tenant publishes
  it, and nothing is asked while the bill is on hold. `late_fee` on the bill shows the fee,
  or why there is none, such as `OFF`. The fee goes on the next monthly bill.
- **Holds:** nothing is suspended or cancelled while the bill is disputed (`DISPUTE`),
  the account has an open fraud case or a lock (`UNDER_REVIEW`, which never says
  which), or a check failed (`CHECK_FAILED`).
- A cancellation comes only after a suspension, and always leaves the full time between
  the two days after the real suspension date.
- A paid bill closes. If the line was suspended, a `RESTORE` step appears once the
  account owes nothing else.

| Route | Body | Answer |
|---|---|---|
| `GET /v1/missed-payment-settings?brand_id=` | | The brand's schedule. `ready` is false when this server cannot run it. |
| `POST /v1/missed-payment-settings` | `{brand_id, timezone, enabled, reason, warn_day?, retry_days?, suspend_day?, cancel_day?}` | The saved schedule. Days left out are the default. |
| `GET /v1/missed-payments?brand_id=&status=&limit=&offset=` | | `{missed_payments, count}`, oldest first, each with its `steps`. Status `OPEN`, `SUSPENDED`, `CANCELLED` or `CLOSED`. |
| `POST /v1/missed-payments/{id}/warning` | `{how}` | The bill. `how` says how the customer was warned, such as "phone call". `409 CONFLICT` when no warning is due, `409 ON_HOLD`. |
| `POST /v1/missed-payment-steps/{id}/start` | | The bill. `409 ON_HOLD`, `409 CONFLICT` (paid, or already started) or `503 CHECK_UNAVAILABLE`: do not act at the carrier. |
| `POST /v1/missed-payment-steps/{id}/finish` | `{carrier_reference}` | The bill, in its new status. |
| `POST /v1/missed-payment-steps/{id}/release` | `{reason}` | The step goes back to `TO_DO`: it was not done at the carrier. |

Reading needs `dunning:read`, the rest `dunning:write` and a signed-in person
(`403 PERSON_REQUIRED` for a service account).

Set up once per environment, or the schedule stays off and says so at startup:

1. In identity-tenancy, create a service account **in the platform tenant** with a client
   credential whose only scopes are `platform:billing:unpaid`,
   `platform:billing:fee-event`, `platform:fraud:case-check`, `platform:account:hold-check` and `platform:message:send`.
2. Set the four variables marked "For the schedule" in section 2.
3. Set up the brand's sender and the four wordings in customer-account.
4. Switch each brand on with `POST /v1/missed-payment-settings`.

| What you see | Cause and fix |
|---|---|
| Startup logs `the missed-payment schedule is OFF` | A setting from step 2 is missing. |
| Alert `MISSED_PAYMENTS_NOT_WORKED` | Billing or the database did not answer. Nothing was changed; the next pass tries again. |
| `warning.status` is `NOT_SENT` | `warning.reason` says why: the brand's sender or wording is missing, or the customer has no verified email. |
| `warning.status` is `NOT_ASKED` | customer-account refuses or does not answer. Compare the service account's scopes with step 1. |
| The alert says `billing could not be asked about a late fee` | billing refuses or does not answer; the rest of the schedule went on. Compare the service account's scopes with step 1. |
| Hold `CHECK_FAILED` stays | fraud-risk or customer-account refuses the check. Compare the service account's scopes with step 1. |
| Billing alert `MISSED_PAYMENT_NOT_APPLIED` | The carrier step was done but billing does not know the plan. Suspend or cancel it by hand in billing. |

**Lesson (2026-12-28), an event could be lost for good:** one failed send to Kafka
marked an event `FAILED`, and nothing read `FAILED` again. A suspension could then
never reach billing. An event now stays `PENDING` until it is sent, and a later event
about the same record waits for it. Quick check: `TestDBEventsAreNotLostOrReordered`.

**Lesson (2026-12-28), a monthly bill is dated the 1st even when it is approved
later:** counting from its date would suspend a customer for days before the bill
existed. The count uses the approval time. Quick check: `TestDayZero`.

---

## 9. Events emitted (transactional outbox)

Each state change writes an event in the same DB transaction (P0-4), drained by
the outbox relay. Names: `dunning.case.opened.v1`, `dunning.case.notice_issued.v1`,
`dunning.case.escalated.v1`, `dunning.case.collections.v1`,
`dunning.case.resolved.v1`, `dunning.case.written_off.v1`,
`dunning.dispute.opened.v1`, `dunning.dispute.investigating.v1`,
`dunning.dispute.resolved_in_favour.v1`, `dunning.dispute.resolved_against.v1`,
`dunning.dispute.partially_adjusted.v1`, `dunning.dispute.written_off.v1`,
`dunning.dispute.closed.v1`, `dunning.case.grace_period_started.v1`,
`dunning.case.warning_issued.v1`, `dunning.case.final_notice_sent.v1`,
`dunning.case.service_restricted.v1`, `dunning.case.service_suspended.v1`,
`dunning.case.payment_retry_attempted.v1`.

Missed payments: `dunning.missed_payment.opened.v1`, `.suspended.v1`, `.restored.v1`,
`.cancelled.v1` and `.closed.v1`, with the bill, its account and its plans in the
payload; and `dunning.missed_payment_settings.saved.v1`.

---

## 10. Quick start

```bash
# 1. start identity-tenancy (token issuer)        :8080
# 2. apply migrations + seed
cd services/dunning-collections-disputes && go run ./seed
# 3. run with federation auth
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server
# 4. smoke test
IDENTITY_URL=http://localhost:8080 ./scripts/smoke_test.sh
```
