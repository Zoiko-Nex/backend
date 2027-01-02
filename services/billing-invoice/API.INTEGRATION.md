# billing-invoice — Frontend API Integration Guide

Everything the frontend needs to integrate with the Billing & Invoice service.
For seeded test data and per-endpoint bodies, see [`seed/SEED.md`](seed/SEED.md).
Live API docs: **http://localhost:8092/swagger**.

This service owns **bill cycles, invoices, line items, credit notes, debit notes**
and the invoice-immutability invariant (domain 9). Invariants the frontend must
respect:

- **Class A immutability (ZN-ADR-012).** Once an invoice is `ISSUED`, no monetary
  field changes. Corrections are credit notes (over-billed) / debit notes
  (under-billed) — never edits. Adding a line item to an issued invoice → `422`.
- **Exact money (ZN-ADR-011).** All amounts are integer **minor units** + currency.
  `55000` + `USD` = `$550.00`. Never floats.
- **Tenant from the token.** `tenant_id`/`brand_id` come from the JWT, never a
  header or body.
- **Ownership boundary.** This service does not compute tax, capture payment, or
  own the ledger — those are Tax & Jurisdiction, Payments, and Finance Fabric.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8092` |
| Token issuer (identity-tenancy) | `http://localhost:8080` |
| Protocol | JSON over HTTP/1.1 |
| gRPC `:50058` | **Internal only — do NOT call from the browser.** |

---

## 2. Configuration

Backend environment variables (see `.env.example`). Not consumed by the
frontend directly, but relevant when standing up a local/dev instance to
integrate against.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `POSTGRES_DSN` | Yes (no default) | — | Postgres DSN for the billing-invoice schema. Missing value fails closed at boot. |
| `ALLOW_INSECURE_DB` | No | `false` | Permits `sslmode=disable`. Local dev only. |
| `GRPC_ADDR` | No | `:50058` | Internal gRPC listen address (mTLS; not for browser use). |
| `HTTP_ADDR` | No | `:8092` | Public REST listen address. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `IDENTITY_JWKS_URL` | No | *(empty)* | JWKS endpoint of identity-tenancy for verifying RS256 JWTs. If empty, requires `ALLOW_DEV_JWT=true`. |
| `JWT_EXPECTED_ISSUER` | No | *(empty)* | Expected `iss` claim on verified JWTs; skipped if empty. |
| `JWT_EXPECTED_AUDIENCE` | No | *(empty)* | Expected `aud` claim on verified JWTs; skipped if empty. |
| `ALLOW_DEV_JWT` | No | `false` | Opt-in to a self-minted, self-trusted dev JWT key when `IDENTITY_JWKS_URL` is empty. Never `true` outside local dev. |
| `TAX_JURISDICTION_GRPC_ADDR` | No | `localhost:50065` | gRPC address of the Tax & Jurisdiction service. |
| `TAX_JURISDICTION_URL` | No | `http://localhost:8089` | REST URL of the Tax & Jurisdiction service. |
| `CUSTOMER_ACCOUNT_URL` | No | `http://customer-account:8081` | REST URL of customer-account. Billing reads the invoiced account's jurisdiction and region from it, with the caller's token. |
| `CATALOGUE_URL` | No | `http://product-catalogue-commercial:8082` | REST URL of the product catalogue. Plan prices are read from it, with the caller's token. |
| `IDENTITY_TOKEN_URL` | For monthly billing | *(empty)* | identity-tenancy `POST /oauth/v1/token`, for this service's own account. |
| `BILLING_CLIENT_ID` / `BILLING_CLIENT_SECRET` | For monthly billing | *(empty)* | A service account in the platform tenant with only the scopes `platform:tax:decide`, `platform:payments:bill-refund`, `platform:dunning:dispute-check` and `platform:finance:period-check`. Never commit the secret. |
| `EVIDENCE_LEDGER_GRPC_ADDR` | For monthly billing | *(empty)* | Evidence Ledger address (`evidence-ledger:50056`). Without it no bill run is issued, no write-off made and no refund approved. |
| `DUNNING_URL` | No | `http://dunning-collections-disputes:8095` | Asked for an open dispute before every refund. |
| `FINANCE_LEDGER_URL` | No | `http://finance-fabric-ledger:8084` | Asked for a closed month before every write-off. |
| `PAYMENTS_URL` | For refunds | *(empty)* | Payments service (`http://payments:8096`). Without it approved refunds wait. |
| `KAFKA_BROKERS` | No | *(empty)* | Comma-separated Kafka brokers: the outbox relay, the payment settlements that mark invoices paid, the refunds, the missed-payment events, and the finished line changes of ordering (`ordering-events`), which suspend, resume, cancel or change the line's plan. |

---

## 3. Auth — federated, no login endpoint here

billing-invoice **verifies** RS256 JWTs issued by identity-tenancy against its
JWKS (`IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`, set on the backend).

| Header | When | Format |
|---|---|---|
| `Authorization: Bearer <token>` | Every route except `/health`, `/swagger*` | JWT from identity-tenancy |
| `X-Correlation-ID: <uuid>` | Optional | Echoed back; auto-generated if omitted |

Missing/invalid token → `401`; token without a billing scope (or admin role) →
`403`. Mint a dev/admin token:

```bash
curl -s -X POST http://localhost:8080/oauth/v1/token \
  -H 'Content-Type: application/json' \
  -d '{"grant_type":"authorization_code","code":"code_pkce_zoikonex_test_value_12345"}'
```

---

**Customers' records (closure item 12).** Reading bills and their notes, balances and PDFs, refund quotes, subscriptions, one bill run (`GET /v1/bill-runs/{id}`), write-offs, fees, refunds and payment reversals also needs the permission `customer:record:back-office`; tenant admins have it, and a service's own token passes. Everyone else gets 403 `IDENTITY_CHECK_NEEDED`: support staff check the customer's identity and use the customer page (customer-account). Every view by a person is logged as `customer.records.viewed`.

## 4. State machines

```
Invoice:    DRAFT ──submit──▶ PENDING_APPROVAL ──issue──▶ ISSUED
                 ↘ cancel                  ↘ cancel              ↘ cancel
                                                                  CANCELLED
            (maker-checker: the user who submits cannot issue; ISSUED is
             monetarily immutable)

Payment:    UNPAID ──▶ PARTLY_PAID ──▶ PAID
                 ↘ write-off closes it ──▶ WRITTEN_OFF
                 ↘ credit notes cover all of it ──▶ CREDITED

Running plan: ACTIVE ◀──▶ SUSPENDED ──▶ CANCELLED (also from ACTIVE)

Bill run:   PREPARING ──▶ READY ──approve──▶ ISSUED
                      ↘ NEEDS_ATTENTION (some accounts failed; tried again hourly)

Offer:      DRAFT ──approve──▶ ACTIVE ──close──▶ CLOSED

Bill cycle: OPEN ──close──▶ CLOSED ──(invoiced)──▶ INVOICED
                 ◀──reopen──┘
```

---

## 5. Endpoints

All `/v1` routes require `Authorization: Bearer <token>`. Money fields are
integer minor units.

### Invoices
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/invoices` | `{account_id, customer_id, currency_code, bill_cycle_id?, invoice_number?}` | `201` Invoice (DRAFT) · `404 ACCOUNT_NOT_FOUND` · `422 ACCOUNT_CUSTOMER_MISMATCH` / `ACCOUNT_JURISDICTION_MISSING` · `403 ACCOUNT_LOOKUP_FORBIDDEN` (the account is read with the caller's own token, so the caller also needs customer read access) · `503 ACCOUNT_LOOKUP_UNAVAILABLE` |
| `GET /v1/invoices` | `?account_id&invoice_number&limit&offset` | `200 {items}`. `invoice_number` is the whole number |
| `GET /v1/invoices/{id}/balance` | — | `200 {due_minor_units, paid_minor_units, written_off_minor_units, owed_minor_units, payment_status, disputed}` of an issued bill. `disputed: null` means disputes could not be checked · `409` not issued |
| `GET /v1/invoices/{id}` | — | `200 {invoice, line_items}` · `404` |
| `POST /v1/invoices/{id}/line-items` | `{line_description, unit_amount_minor_units, tax_amount_minor_units?, quantity?}` | `201` · `422` if not DRAFT |
| `POST /v1/invoices/{id}/submit` | — | `200` PENDING_APPROVAL · `401` no identity · `422` not DRAFT |
| `POST /v1/invoices/{id}/issue` | `{evidence_id?}` | `200` ISSUED · `403 SELF_APPROVAL` if you submitted it · `409 BILL_DETAILS_MISSING` · `422` not PENDING_APPROVAL |
| `POST /v1/invoices/{id}/cancel` | `{reason?, evidence_id?}` | `200` CANCELLED · `422` |

### Credit / debit notes (invoice must be ISSUED)
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/invoices/{id}/credit-notes` | `{reason_code, amount_minor_units, tax_minor_units?, reason_description?}` | `201` · `422` if not ISSUED |
| `GET /v1/invoices/{id}/credit-notes` | — | `200 {items}`: `id, note_number, status, reason_code, reason_description?, amount_minor_units` (tax included)`, currency_code, issued_at` |
| `GET /v1/invoices/{id}/credit-notes/{note_id}/pdf`, `/debit-notes/{note_id}/pdf` | — | `200 application/pdf` · `404` · `409 BILL_DETAILS_MISSING` |
| `POST /v1/invoices/{id}/debit-notes` | `{reason_code, amount_minor_units, tax_minor_units?}` | `201` · `422` |
| `GET /v1/invoices/{id}/debit-notes` | — | `200 {items}` |

### Bill cycles
| Method & Path | Body | Success |
|---|---|---|
| `POST /v1/bill-cycles` | `{account_id, customer_id, cycle_type?, cycle_start_at?, cycle_end_at?, jurisdiction_code?}` | `201` |
| `GET /v1/bill-cycles` | `?account_id&limit&offset` | `200 {items}` |
| `GET /v1/bill-cycles/{id}` | — | `200` · `404` |
| `POST /v1/bill-cycles/{id}/close` | — | `200` CLOSED · `422` |

### Monthly billing
Every line's plan is billed on the 1st of the month, in the brand's time zone, one
invoice per account and currency. A customer who joins mid-month pays only the
remaining days at sign-up (`signup-quotes`); their first full bill is the next 1st.

| Method & Path | Body | Success |
|---|---|---|
| `GET /v1/billing-settings` | `?brand_id` | `200` · `404` never set |
| `POST /v1/billing-settings` | `{brand_id, timezone, enabled, auto_issue, reason}` | `200`. The person saving it is the recorded approver. `auto_issue: true` issues each month without a person approving · `503 MONTHLY_BILLING_NOT_CONFIGURED` |
| `GET /v1/signup-quotes` | `?brand_id&product_id&price_rule_id` | `200 {monthly_minor_units, due_now_minor_units, days_charged, days_in_month, next_bill_on}`, before discount and tax |
| `POST /v1/subscriptions` | `{brand_id, account_id, customer_id, line_reference, product_id, price_rule_id, first_bill_on?}` | `201`. The price is read from the catalogue. The first bill is on the next 1st, or on `first_bill_on` (the 1st of a later month, within a year) for a line moved to ZoikoNex (#193) · `409` the line already has a plan · `422 PRICE_UNUSABLE`, also when the plan is not cleared for sale (catalogue `sellable`) |
| `GET /v1/subscriptions` | `?account_id&limit&offset` | `200 {data}` |
| `GET /v1/subscriptions/{id}` | — | `200` with its offers and paid cycles |
| `POST /v1/subscriptions/{id}/change-plan` | `{product_id, price_rule_id}` | `200`. Billed from the next bill on; earlier bills do not change |
| `POST /v1/subscriptions/{id}/suspend`, `/resume`, `/cancel` | `{reason}` | `200`. Months begun while suspended are not billed later |
| `POST /v1/subscriptions/{id}/hold` | `{reason}` | `200`. The plan runs on, but no bill and no fee is made from it until the hold is ended · `409` held already, or cancelled |
| `POST /v1/subscriptions/{id}/end-hold` | `{reason, first_bill_on, billed_elsewhere_to or never_billed_elsewhere: true}` | `200`. Bills are made from `first_bill_on` (the 1st of a later month) on; the months held are never billed · `400` when neither or both of the last two are given, or a day would be billed by both systems · `409` not held |
| `GET /v1/trial-bills?brand_id=&month=YYYY-MM` | — | `200 {month, tax_included: false, lines[{subscription_id, line_reference, account_id, plan_name, monthly_, net_minor_units, discounts[], internal, hold_reason}], totals[]}`: what the held plans would be billed, before tax. Nothing is stored, numbered, sent or posted. Needs `customer:record:back-office` |
| `POST /v1/subscriptions/{id}/promotions` | `{promotion_id}` | `201` · `422 NOT_ELIGIBLE` |
| `GET /v1/promotions` | — | `200 {data}` |
| `POST /v1/promotions` | `{brand_id, code, name, percent_bps, max_paid_cycles, product_ids, combinable, enrol_from, enrol_until, terms_reference}` | `201` DRAFT; the same `code` again makes the next version |
| `POST /v1/promotions/{id}/approve` | — | `200` · `403 SELF_APPROVAL` (a super admin may approve their own) |
| `POST /v1/promotions/{id}/close` | — | `200`. No new customers; those in it keep their cycles |
| `GET /v1/bill-runs`, `GET /v1/bill-runs/{id}` | `?brand_id` | `200`; the single run lists each account's invoice or error |
| `POST /v1/bill-runs` | `{brand_id}` | `202`. Asks for a run now instead of at the next hour |
| `POST /v1/bill-runs/{id}/approve` | — | `200`. Approves the invoices prepared so far; one added later needs a new approval · `409 BILL_DETAILS_MISSING` |
| `POST /v1/invoices/{id}/write-offs` | `{reason, amount_minor_units?, accounting_date?}` | `201` POSTED, or `202` PENDING when a second person must approve. No amount means everything owed · `409` more than is owed, or one is already waiting · `409 WRITE_OFFS_OFF`, `PERIOD_CLOSED` · `403 TENANT_PERMISSION_REQUIRED` |
| `GET /v1/write-offs` | `?invoice_id&status&from&to&limit&offset` | `200 {data}`, newest first: PENDING, POSTED and REJECTED. `from` and `to` are accounting dates |
| `POST /v1/write-offs/{id}/approve` | `{note?}` | `200` POSTED · `403 SELF_APPROVAL` if you asked for it · `409` the customer has paid since, so it is more than is owed |
| `POST /v1/write-offs/{id}/correct` | `{reason, accounting_date?}` | `201` or `202` as for a write-off · `409` not posted, already corrected, or `PERIOD_CLOSED` |
| `POST /v1/write-offs/{id}/reject` | `{note}` | `200` REJECTED. The bill is unchanged |
| `GET /v1/bill-details` | `?brand_id` | `200 {data}`, newest version first |
| `POST /v1/bill-details` | `{brand_id, brand_name, legal_name, address, support_phone?, support_email?, website?, note?, logo?, reason}` | `201`. `logo` is a PNG or JPEG in base64, at most 200 KB and 1600 by 800 pixels; leave it out for none. Who bills issued from now on come from. A phone or an email is required. Needs a tenant admin or `billing:bill-details:manage` |
| `GET /v1/billing-figures?brand_id=&from=&to=` | — | `200 {internal_plans, months[{month, currency_code, bills, billed_, tax_, credited_, debited_, paid_, paid_back_, written_off_minor_units}], now[{currency_code, outstanding_, overdue_minor_units, unpaid_bills, active_plans, active_plans_minor_units}]}`. Months are `YYYY-MM` in UTC, 24 at most. Counted from the bills each time; cancelled bills and voided notes are left out |
| `GET /v1/billing-month?brand_id=&from=&to=` | — | The same answer for a platform service with scope `platform:billing:figures`; `X-Tenant-ID` names the tenant |
| `GET /v1/invoices/{id}/pdf` | — | `200 application/pdf`, tagged for screen readers · `409 BILL_DETAILS_MISSING` the brand has none yet · `409 CONFLICT` the lines do not add up, or a character cannot be printed |
| `POST /v1/invoices/{id}/email` | — | `200 {message_id, status, reason?, accepted_at?}`: emails an issued bill now, however old. One already sent is not sent again: resend it in customer-account · `409` not issued · `503 EMAIL_UNAVAILABLE` |
| `POST /v1/holder-lookups` | `{by: "BILL", value}` | `200 {customer_ids}`: whose bill has this number. **Service only**, scope `platform:billing:holder`, tenant in `X-Tenant-ID` |
| `GET /v1/customer-records/{id}` | — | `200 {bills, plans}`: the customer's latest 50 of each, bills with what is still owed. **Service only**, scope `platform:billing:customer-record`, tenant in `X-Tenant-ID` |
| `POST /v1/line-plans` | `{customer_id, line_references, product_id?, price_rule_id?}` | `200 {plan, new_plan, suspended_for_missed_payment}`: the line's running plan (null when billing has none) and, given a plan, its monthly price before tax, the bill it starts with and the offers that end · `409` more than one running plan. **Service only**, scope `platform:billing:line-plan`, tenant in `X-Tenant-ID` |
| `GET /v1/issued-bills/{id}/pdf` | — | **Service only**, scope `platform:billing:issued-bill`: the PDF for the email. `404` when it is not issued or was cancelled |
| `GET /v1/issued-bills/{id}/credit-notes/{note_id}/pdf` | — | **Service only**, same scope: the PDF of a credit note for its email. `404` when it was cancelled |
| `GET /v1/refund-policies` | `?brand_id` | `200 {data}`, newest version first, withdrawn ones too |
| `POST /v1/refund-policies` | `{brand_id, effective_from, rules, disclosure, terms_reference, second_person_required?, reason}` | `201`. Needs a tenant admin or `billing:refund-policy:manage`; `billing:write` is not enough · `400` when `effective_from` is today or earlier · `409` when a scheduled version starts later |
| `POST /v1/refund-policies/{id}/withdraw` | `{brand_id, reason}` | `200`. Only before it starts · `409` afterwards |
| `GET /v1/invoices/{id}/refund-quote` | `?case&payment_id&subscription_id&service_ended_on` | `200 {allowed_minor_units, proof_required, policy_version, disclosure, payments}`. Changes nothing |
| `POST /v1/invoices/{id}/refunds` | `{case, reason, amount_minor_units?, payment_id?, subscription_id?, service_ended_on?, service_not_available?, proof?, exception_reason?}` | `201` decided, `202` PENDING when a second person must approve. No amount means all the policy allows |
| `GET /v1/bill-refunds` | `?invoice_id&status&limit&offset` | `200 {data}` |
| `POST /v1/bill-refunds/{id}/approve` | `{note?}` | `200` · `403 SELF_APPROVAL` if you asked for it |
| `POST /v1/bill-refunds/{id}/reject` | `{note}` | `200`. Only while PENDING |
| `POST /v1/bill-refunds/{id}/send` | — | `200`. Sends an APPROVED refund again; safe to repeat |
| `GET /v1/payment-reversals` | `?invoice_id&status&limit&offset` | `200 {data}`: bill payments a customer's bank took back |
| `POST /v1/payment-reversals/{id}/decide` | `{outcome, bill?, discount_month?, reason}` | `200` · `409` already decided. See **Bank reversals** |
| `GET /v1/fee-rules` | `?brand_id` | `200 {data}`, newest version first |
| `POST /v1/fee-rules` | `{fee_type, kind, effective_from, ...}`, see **Fees** | `201` DRAFT. Fees need a tenant admin or `billing:fee-rule:manage` |
| `POST /v1/fee-rules/{id}/submit` `/publish` `/suspend` `/retire` | `{reason}` | `200` · `400` on publish lists every missing field |
| `GET /v1/fee-quotes` | `?brand_id&product_id&jurisdiction_code` | `200 {data}`: what checkout must show. An off fee is not in it; a promised one has `free: true` |
| `GET /v1/fees` | `?account_id&invoice_id&status&limit&offset` | `200 {data}`: PENDING, BILLED and WAIVED |
| `POST /v1/fees/{id}/waive` | `{reason}` | `200`. Only while PENDING; a billed fee is refunded instead |
| `POST /v1/fee-events` | `{fee_type, event_reference, subscription_id, occurred_at, no_hold}`, or for LATE_PAYMENT `{fee_type, invoice_id, no_hold}` | `200 {charged, reason?, fee?}`. **Service only**: scope `platform:billing:fee-event`, tenant in `X-Tenant-ID` |
| `GET /v1/write-off-settings` | — | `200 {approval_mode, super_admin_allowed, super_admin_until}`. `approval_mode` is empty until the tenant chooses |
| `POST /v1/write-off-settings` | `{approval_mode, super_admin_allowed?, super_admin_until?, reason}` | `200`. Needs a tenant admin or `billing:write-off-settings:manage`; `billing:write` is not enough · `403 TENANT_DECISION` for a super admin |

**Internal lines (#193).** Ordering says which lines the company group uses itself (`ordering.line_allocation.changed.v1`, consumer group `billing-invoice-internal-lines`). Their plan is marked `internal`, and one that was never billed is put on hold, whether it was started before or after the line was marked. Only a person ends a hold. Internal plans and the bills that charge them are in no figure except `internal_plans`. Events: `billing.subscription.held.v1`, `billing.subscription.hold_ended.v1`, `billing.subscription.internal_changed.v1`. An event that cannot be applied raises the log alert `INTERNAL_LINE_NOT_APPLIED`.

**Who may write off a bill.** The tenant decides (ZN-CLO-61-DEC-001, section 6). Until
its admin sends `approval_mode`, nobody can: `WRITE_OFFS_OFF`. `SINGLE_AUTHORIZED` posts
what one authorised person asks; `DUAL_CONTROL` waits for someone else. A waiting
write-off keeps the rule it was asked under. The platform's super admin may write off,
alone, only while the tenant has `super_admin_allowed` on, and `super_admin_until` can end
that by itself. A super admin cannot switch it on: the tenant's own admin does, with their
own login. Every write-off stores its `approval_mode`.
A write-off is an accounting entry. It is not a refund, sends the customer nothing and
does not by itself release them from the debt.

**Confirming with the authenticator app.** Asking for, approving and correcting a write-off
need `X-Step-Up-Token`: the person sends their current code to identity-tenancy, `POST
/v1/me/step-up` with purpose `billing.write-off`, and uses the token for up to five minutes.
Without it the answer is `403 STEP_UP_REQUIRED`. A person with no authenticator app set up
cannot write off a bill (`POST /v1/me/mfa/enrol`). Rejecting one needs no confirmation. The
time is kept in the evidence.

**Correcting a write-off.** A posted one is never edited. `correct` adds a linked entry
(`corrects_write_off_id`) for the whole amount, under the same rules on who may; the
customer owes that amount again, with lateness counted from then. To change the amount,
correct it and write off the right one. A missed-payment case that already ended does not
start again: staff chase the bill.

**Closed months.** `accounting_date` (today if left out) is the day the entry belongs to. It
cannot be in the future or before the bill, nor in a month the tenant closed in the finance
ledger (`409 PERIOD_CLOSED`); this is checked again on approval. If the ledger does not
answer, nothing is written off: `503 CHECK_UNAVAILABLE`. The ledger journal itself is not
posted yet: `billing.write_off.posted.v1` carries what it needs, and Finance has to name the
accounts.

A super admin acts for a tenant by sending `X-Tenant-ID` on these routes and on the
invoice reads. The three that ask another service with the caller's token
(`signup-quotes`, starting a plan, `change-plan`) use the caller's own tenant.

**Discount rules.** One discount per plan charge: the one that saves the most, or
several together only when every one of them allows it. It comes off the plan price
before tax, as its own line. A cycle counts once, when that invoice is fully paid. A
written-off or unpaid bill does not count, and no new discount is given while a
discounted bill is unpaid. Changing to another plan in the offer keeps the remaining
cycles; changing to one outside it ends the offer.

**Refunds.** Each tenant writes its own refund policy per brand; nobody on the platform
approves it. A version never changes and starts on a later day. A bill keeps the version
in force on its issue date, so new terms never reach back.

- `rules` is a list of `{case, pays, product_ids?, percent_bps?, within_days?, proof_required?}`.
  `case`: `NO_SERVICE`, `PART_SERVICE`, `ACTIVATION_FAILED`, `CANCELLED`, `GUARANTEE`, `OTHER`.
  `pays`: `FULL`, `UNUSED_DAYS` (needs `service_ended_on`, the last day with service),
  `PERCENT` or `NONE`. A rule that names products beats a general one. `within_days`
  counts from the payment.
- `GUARANTEE` is a money-back promise such as "cancel within 14 days". `within_days` is
  required and runs from the day the plan started to the day it was cancelled; the refund
  may be asked for later, and use of the service does not matter. It gives nothing while
  the plan still runs. The plan's start is taken as the activation, so start a plan here
  on the day its line is activated.
- More than the policy allows, or a refund where there is no policy, needs an
  `exception_reason`, which is kept.
- `NO_SERVICE` needs `service_not_available: true` and `proof`. A customer who had
  service and did not use it is another case.
- A super admin's refund is approved at once. For tenant staff the policy in force today
  decides; without one, a second person approves.
- `APPROVED` means decided, not paid. Billing then asks payments to send the money. If
  payments cannot, `status_note` says why and `/send` tries again. The bill changes only
  at `PAID`: a credit note is made and `payment_status` becomes `REFUNDED` when all of it
  went back. The credit note carries tax in the same share as the whole bill.
- A payment that paid a bill can be refunded only here. Payments refuses it by hand.

**Fees.** Every fee is off until the tenant publishes a rule for it (ZN-CLO-61-DEC-001).
Nothing is seeded and no amount is assumed. `fee_type`: `ACTIVATION`, `SIM_CARD`,
`STANDARD_DELIVERY`, `EXPRESS_DELIVERY`, `LATE_PAYMENT`, `REACTIVATION`,
`SIM_REPLACEMENT`, `RESTOCKING`.

- `PROMISED_FREE` is not the same as off. It beats every charge for the plans it names,
  and a customer who joined under it keeps it after it is retired. It cannot be suspended.
- `CHARGE` is published only with an amount (`amount_minor_units`; for a late payment
  also `percent_bps` with `max_minor_units`), `label`, `disclosure`, `terms_reference`,
  `seller_legal_name`, `tax_category`, `commercial_sign_off`, `finance_sign_off` and at
  least one of `legal_reviews`. The tenant publishes alone; nobody on the platform approves.
- `legal_reviews` clears one state each, until `valid_until`. A customer in a state without
  one is not charged; other states are not affected.
- A rule's terms never change: write a new version. It reaches only customers who took
  their plan on or after its start.
- `suspend` stops a fee at once, also for fees waiting for a bill. `publish` starts it again.
- The service that saw the event reports it, after checking that no dispute, fraud or Safe
  Connections case holds the customer (`no_hold`). One event is charged once. The fee goes
  on the account's next monthly bill as its own line, with its own tax.
- A bill is late once. The fee counts from the due date, or the day the bill was
  really issued when that is later, plus `grace_days`, on what is still
  owed without earlier late fees. It must name its plans: a prepaid plan that ran out is not
  a debt.
- Refund rules leave fees out, unless the fee is `refundable`.

**Late payments are reported** by dunning's missed-payment schedule. Nothing reports the other
events yet, so no other fee can be charged even when one is published.

**Bank reversals.** When a customer's bank takes a payment back (a chargeback), payments
reports it and it appears here as `OPEN`. The bill stays paid until a person records the end
with `decide`; payments does not report who won.

- `TENANT_WON`: the payment stands. Nothing changes.
- `CUSTOMER_WON`: the payment comes off the bill. `bill: OWED` means the customer still owes
  it; `CLOSED` makes a credit note, so nothing is owed.
- `discount_month` is the tenant's choice, only with `CLOSED`: `KEEP` (the default) leaves the
  month used, `GIVE_BACK` returns it. Nothing gives it back by itself.
- Lateness of a bill that is `OWED` again counts from the decision: no fee for the past.
- A bill that is `OWED` again is followed by the missed-payment schedule only if it was never
  followed before. Otherwise staff chase it.

**No refund while the customer could be paid twice.** Asking for, approving or sending a
refund answers `409 REFUND_BLOCKED` while a bank reversal is open or the bill has an open
dispute, and for good once the bank took that payment back; a refund that is still waiting
then can only be rejected. It answers `503 CHECK_UNAVAILABLE` when disputes cannot be checked.

**The discount month.** When a bill is fully refunded and every refund on it was
`NO_SERVICE`, its discount month is given back, once. An offer that had ended because its
months were used opens again. A part refund or another case gives nothing back.

**Not covered yet.** The part month paid at sign-up has no invoice, so no refund rule
reaches it: a guarantee refund here covers the monthly bills only, and the sign-up payment
must be refunded in payments. A fee is billed with the next monthly bill, not at sign-up,
and an account that has no further bill is never charged a waiting one. A partly credited
bill that is then paid counts as paid; that still needs a rule.

> JSON keys on returned objects are PascalCase (`InvoiceID`, `TotalMinorUnits`,
> `Status`, …) — they mirror the Go aggregate. Read with that exact casing.

---

## 6. Error envelope

```json
{ "code": "BUSINESS_ERROR", "message": "invoice is ISSUED — monetary fields are immutable", "retryable": false }
```

| HTTP | `code` | Meaning |
|---|---|---|
| `400` | `INVALID_INPUT` | Malformed body or missing required field. |
| `401` | `UNAUTHORIZED` / `MISSING_TENANT` / `IDENTITY_REQUIRED` | Missing/invalid token, no tenant claim, or no caller identity to record on a submit/issue. |
| `403` | `SELF_APPROVAL` | The caller submitted this invoice, or asked for this write-off or refund, so a different user must approve it. |
| `403` | `UNAUTHORIZED` | Token lacks a billing scope / admin role. |
| `404` | `NOT_FOUND` | No such invoice / bill cycle for this tenant. |
| `403` | `PERSON_REQUIRED` | An approval was asked by a machine identity. |
| `409` | `CONFLICT` / `VERSION_CONFLICT` / `RUN_NOT_READY` / `MONTHLY_BILLING_OFF` | The current state does not allow it. |
| `422` | `NOT_ELIGIBLE` / `PRICE_UNUSABLE` | The offer or the catalogue price cannot be used for this plan. |
| `503` | `CATALOGUE_UNAVAILABLE` / `EVIDENCE_UNAVAILABLE` / `MONTHLY_BILLING_NOT_CONFIGURED` | A needed service is missing; nothing was changed. |
| `422` | `BUSINESS_ERROR` | Illegal transition, immutability violation, or note on a non-issued invoice. |
| `500` | `INTERNAL_ERROR` | Unexpected fault (`retryable: true`). |

---

## 7. Monthly billing: setup and problems

Set up once per environment, or monthly billing stays off and says so at startup:

1. In identity-tenancy, create a service account **in the platform tenant** with a
   client credential with only the scopes `platform:tax:decide`, `platform:payments:bill-refund`, `platform:dunning:dispute-check` and `platform:finance:period-check`.
2. Set `IDENTITY_TOKEN_URL`, `BILLING_CLIENT_ID`, `BILLING_CLIENT_SECRET` and
   `EVIDENCE_LEDGER_GRPC_ADDR` here.
3. Each brand needs an active tax policy that covers its plans' tax category, or
   its run ends in `NEEDS_ATTENTION`.
4. Switch the brand on with `POST /v1/billing-settings`.

| What you see | Cause and fix |
|---|---|
| Startup logs `monthly billing is OFF` | A setting from step 2 is missing. |
| Run is `NEEDS_ATTENTION` | Open the run: each failed account shows its error. Fix it; the next hourly pass bills only those accounts. |
| `the tax service gave no real decision` | tax-jurisdiction answered with its fallback. A guessed tax is never billed. |
| Alert `MISSED_PAYMENT_NOT_APPLIED` | The carrier suspended, restored or cancelled a line, but its plan is unknown here. Correct the plan by hand. |
| Alert `BANK_REVERSAL_NOT_RECORDED` | A bank took back a payment that no bill here matches. Compare the payment in payments with its invoice. |
| Write-offs answer `CHECK_UNAVAILABLE` | finance-fabric-ledger refuses or does not answer. Compare the service account's scopes with the list above. |
| Refunds answer `CHECK_UNAVAILABLE` | dunning refuses or does not answer. Compare the service account's scopes with the list above. |
| Alert `REFUND_NOT_RECORDED` | Payments sent money back that no approved refund here matches. Compare the refund in payments with `GET /v1/bill-refunds?invoice_id=`. |
| A refund stays `APPROVED` | Read its `status_note`. `PAYMENT_GATEWAY_NOT_CONFIGURED`: Stripe is not connected yet. `FORBIDDEN`: the service account lacks `platform:payments:bill-refund`. Then call `/send`. |
| Alert `SETTLEMENT_NOT_RECORDED` | A payment names an invoice that is unknown, not issued or in another currency. Record it by hand. |

**Who a bill comes from** (ZCG-US-BILL-001). No bill is issued, by a person or
automatically, until its brand has bill details: `409 BILL_DETAILS_MISSING`. Prepared
bills wait, and automatic issue picks them up on its next pass after the details are
added. The details are data per tenant and brand, never in the code.

**The bill PDF.** An issued bill's PDF is made the first time it is opened, with the
bill details in force when it was issued, and kept: later openings give the same
file, whatever changed since. Payments, credit notes and refunds after issue are not
on it. A bill not issued yet, or cancelled, gives a marked copy that is not kept. The
legal seller is what the tenant states from its signed terms; it is never guessed
from the brand. The PDF holds no customer name or address: the kept file could not
be erased with the rest of the customer's data. Taxes are listed by name when
tax-jurisdiction gave them, otherwise as one amount.

**The PDF of a credit or debit note** is made once and kept like a bill's, with the bill
details in force when the note was issued. It names the bill it corrects. It says
"Refund" or "Correction"; the staff's own reason is never printed, as it may not be meant
for the customer.

**Lesson (2026-12-29), a list of notes showed blank rows:** the list answered the internal
Go fields (`CreditNoteNumber`) while creating one answered `note_number`, which the console
reads. Lists now use the same DTO. Quick check: `TestNotesAreListedAsTheConsoleReadsThem`.

**Emailing credit notes.** The same is done for credit notes, in the wording
`CREDIT_NOTE`. A brand without that wording still gets its bills out. Debit notes are
not emailed.

**Emailing bills.** After each pass billing asks customer-account to email every bill
issued in the last 7 days whose email has not left, in the brand's own approved
`BILL_READY` wording. No wording, no confirmed sender or no mail server: nothing is sent
and nothing fails. A bill older than 7 days goes only when a person asks, so a brand that
sets up its email late does not send old bills all at once. `email_status` on a bill run's
items is customer-account's last answer; `ACCEPTED` means the mail server took it, not that
it arrived. Billing's service account needs scope `platform:message:send`.

**Lesson (2026-12-29), a small credit lost its minus sign:** `money.ToDisplayString`
wrote -50 as `0.50`, so a 50 cent discount looked like a charge. Quick check:
`TestToDisplayString`.

Missed bills are followed by dunning-collections-disputes (its API guide, section 8).
It reads `GET /v1/unpaid-bills?brand_id=&invoice_id=&after=`: issued bills with plans
that still owe money, up to 200 at a time, by invoice id. Ask again with `after` set to
the last id until the answer is empty. **Service only**: scope
`platform:billing:unpaid`, tenant in `X-Tenant-ID`. When a carrier step is done, its
event suspends, resumes or cancels the plans here. A plan that staff suspended for
another reason is not resumed.

**Lesson (2026-12-28), a finished run was reopened at once:** the run looks again
for due months until none is new, and an account that had just failed was still due,
so the run went back to `PREPARING` and could never be approved. Each month is now
worked once per pass. Quick check: `TestDBApprovalAndRecovery`.

**Lesson (2026-12-28), an event without a brand stopped the whole save:** saving the
write-off choice failed with `invalid input syntax for type uuid: ""`, because it has no
brand and the outbox was given an empty text. `CreateOutbox` now stores no brand. Quick
check: `TestDBWriteOffIsTheTenantsChoice`.

**Lesson (2026-12-28), a parameter used as two types:** PostgreSQL refuses a
statement that uses one parameter as both `varchar` and `text` (`42P08`). Unit tests
with fakes cannot see it. Cast it (`$3::varchar`) and run the statement on a real
database.

## 8. Quick verification

```bash
bash ./scripts/smoke_test.sh    # expect: ✔ All N endpoint checks passed.
```

See [`seed/SEED.md`](seed/SEED.md) for fixed IDs and copy-paste curl examples.

## Invoice jurisdiction

A new invoice takes its `jurisdiction_code` and `data_residency_region` from the account in customer-account, which owns them. Line items use the invoice's region. Billing reads the account with the caller's own token, so the caller also needs read access to customer-account. If the account is unknown, belongs to another customer, or has no jurisdiction, the invoice is refused; billing never assumes a jurisdiction.
