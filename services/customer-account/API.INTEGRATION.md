# customer-account — Frontend API Integration Guide

Everything the frontend needs to integrate with the customer-account service.
For seeded test data and per-endpoint request/response bodies, see
[`seed/SEED.md`](seed/SEED.md). Live API docs: **http://localhost:8081/swagger**.

This service owns the **Party → Customer → Account** domain (TMF629/TMF666-shaped)
with three platform invariants the frontend must respect:

- **ZN-ADR-013 — PII is vaulted.** Send a name or contact detail once, when it is
  created or changed; this service puts it in the identity-tenancy vault. Reads return
  `pii_token` and masked hints, never plaintext.
- **ZN-ADR-011 — Exact money.** Credit limits are **integer minor units + currency
  code**, never floats. `50000` + `USD` = `$500.00`.
- **ZN-ADR auth — Tenant from the token.** `tenant_id`/`brand_id` come from the
  JWT, never from a header or body.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8081` |
| Token issuer (identity-tenancy) | `http://localhost:8080` |
| Protocol | JSON over HTTP/1.1 |
| gRPC `:50052` | **Internal service-to-service only — do NOT call from the browser.** |

> The frontend talks **only** to the REST gateway on `:8081`. Ignore gRPC.

---

## 2. Configuration

Backend environment variables (see `.env.example`). The frontend doesn't set
these, but they explain the auth/CORS behaviour described below.

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `GRPC_ADDR` | No | `:50052` | Internal gRPC address (service-to-service only). |
| `HTTP_ADDR` | No | `:8081` | Public REST gateway address. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allow-list. |
| `POSTGRES_DSN` | **Yes** | *(none)* | DB connection string. Fails closed at boot if unset (CLAUDE.md §15). |
| `ALLOW_INSECURE_DB` | No | `false` | Local-dev-only opt-in to allow `sslmode=disable` in `POSTGRES_DSN`. |
| `IDENTITY_JWKS_URL` | No | *(empty)* | identity-tenancy JWKS endpoint used to verify RS256 JWTs. Empty ⇒ dev fallback. |
| `ALLOW_DEV_JWT` | No | `false` | Must be `true` to allow the self-signed dev key fallback when `IDENTITY_JWKS_URL` is empty. Fails closed otherwise. |
| `JWT_EXPECTED_ISSUER` | No | *(empty)* | If set, incoming JWTs must match this `iss` claim. |
| `JWT_EXPECTED_AUDIENCE` | No | *(empty)* | If set, incoming JWTs must match this `aud` claim. |
| `EVIDENCE_LEDGER_GRPC_ADDR` | For writes | *(empty)* | Evidence Ledger. Without it line protection, contact changes and erasure are refused. |
| `IDENTITY_URL`, `IDENTITY_TOKEN_URL`, `PII_CLIENT_ID`, `PII_CLIENT_SECRET` | For contact details | *(empty)* | The PII vault and this service's account for it: a service account of the platform tenant with scopes `platform:pii:store`, `platform:pii:read:security_alert`, `platform:pii:read:service_message`, `platform:pii:read:customer_care`, `platform:pii:search`, `platform:pii:erase` and, for the terms a customer agrees to, `platform:brand-terms:read`. Any unset: contact details, alert emails and erasure are refused, and no customer message is sent. |
| `BILLING_URL` | For emailing bills | `http://billing-invoice:8092` | Where the bill's PDF is read, with the service account above, which also needs scope `platform:billing:issued-bill`. The customer search asks it whose bill it is: scope `platform:billing:holder`. |
| `ORDERING_URL` | For the customer search | `http://order-management-provisioning:8083` | Whose SIM, line or order it is. Scope `platform:order:holder` on the same service account. |
| `ORDERING_URL`, `BILLING_URL`, `PAYMENTS_URL`, `FRAUD_RISK_URL` | For the customer page | the last two: `http://payments:8096`, `http://fraud-risk:8090` | What a customer has in each service. Scopes `platform:order:customer-record`, `platform:billing:customer-record`, `platform:order:line-action` and `platform:billing:line-plan` (changes to lines), `platform:payments:customer-record` and `platform:fraud:customer-record` on the same service account. |
| `SMTP_HOST`, `SMTP_FROM_ADDRESS` (and `SMTP_*`) | For email | *(empty)* | Mail server for verification codes and customer messages. Unset: none is sent. |
| `KAFKA_BROKERS` | No | *(empty)* | Comma-separated brokers for the transactional outbox relay. Empty disables publishing, and reading `ordering-events` (group `customer-account-number-changes`): a finished number change moves the line's locks and PIN to the new number. Alert `LINE_LOCK_NOT_MOVED` means one could not be moved; the new number stays held until a person fixes it. |

---

## 3. Auth — federated, no login endpoint here

customer-account does **not** authenticate users. It **verifies** RS256 JWTs
issued by identity-tenancy against that service's JWKS
(`IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks`, configured on the
backend). Your flow:

```
  ┌─ identity-tenancy ───────────────────────────────────────────────┐
  │ POST /v1/sessions  (email+pwd, X-Tenant-ID)  → access_token       │
  │   …or POST /oauth/v1/token (machine / dev)   → access_token       │
  └───────────────────────────────────────────────────────────────────┘
                         │  Bearer <access_token>
                         ▼
  ┌─ customer-account ───────────────────────────────────────────────┐
  │ Authorization: Bearer <token>  →  tenant/brand read from claims   │
  └───────────────────────────────────────────────────────────────────┘
```

There are **only two headers** that matter:

| Header | When | Format |
|---|---|---|
| `Authorization: Bearer <token>` | Every route except `/health`, `/swagger*` | JWT from identity-tenancy |
| `X-Correlation-ID: <uuid>` | Optional | Echoed back in the response + error body; auto-generated if omitted. **Log it.** |

> **No `X-Tenant-ID` header.** Sending one is ignored — the tenant is bound to the
> token. This differs from identity-tenancy.

### Dev token (quick start)

```js
const tok = await fetch("http://localhost:8080/oauth/v1/token", {
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ grant_type: "authorization_code", code: "code_pkce_zoikonex_test_value_12345" }),
}).then(r => r.json());
// tok.access_token → use as Bearer against :8081
```

Token lifetime is **15 minutes**. identity-tenancy regenerates its signing key on
restart, so re-mint after restarting it; customer-account refreshes the JWKS
automatically (5-min cache).

---

## 4. The two domain invariants the UI must encode

### 3a. PII vault (ZN-ADR-013)
Send the name when creating or renaming a party. This service puts it in the
identity-tenancy vault itself and keeps only the token; no response, event or log
carries the name. A `pii_token` is not accepted over HTTP. Without the vault settings
(`IDENTITY_URL` and the others in §1) no party can be created: 503 `VAULT_UNAVAILABLE`.

**Lesson (2026-12-29), customers with no name:** the form asked staff for a `pii_token`
that no screen could give them, and any UUID was accepted. The form also sent party type
`ORGANISATION` and customer type `BUSINESS`, which do not exist, so adding a company
always failed. Quick check: `TestPartyNeedsAName`.

Erasure happens only through an approved privacy request (see Privacy requests below).
Under this model it crypto-shreds the subject's per-subject vault
key rather than deleting rows, so the vaulted PII becomes
permanently unrecoverable while the customer record, ledger and evidence chain
stay intact (CLAUDE.md P0-7). The erasure is recorded in the Evidence Ledger, whose
id is stored, with the request id as reference. If the vault
or the ledger cannot be used, the erasure is refused and the customer is not
marked erased. It is also refused while another customer record that is not erased
has the same party.

**Contact details and addresses** are given to this service in plain text once,
over the routes in §6, and it puts them in the vault. It keeps a token and a masked
hint; for an address also the state, postal code and country, because the port-out
ZIP check must answer within two seconds.
- A detail is never overwritten. The earlier one stays as REPLACED, and for 30 days
  a security alert goes to the earlier verified email, not the new one.
- **Once a customer has service (ACTIVE or SUSPENDED), adding or replacing answers
  409 `NOTICE_REQUIRED`.** 47 CFR 64.2010(f) requires telling the customer at once
  when an address of record is created or changed, and no channel for that notice is
  approved yet (CL05-05). Collect the details before activation.

### 3b. Exact money (ZN-ADR-011)
```js
// reading
const dollars = account.credit_limit_minor_units / 100;        // 50000 → 500.00
// writing $250.00
body.credit_limit_minor_units = Math.round(250.00 * 100);      // 25000
body.credit_limit_currency_code = "USD";
```
Never send a decimal `credit_limit`. The float column was removed (ADR-011).


### 3c. Safe Connections cases (47 CFR Part 64 Subpart II)
**Account lock (64.6402(k), (l)).** While a case is COMPLETE and open
(`account_locked`), SIM changes, port-outs and line cancellations are refused on
every line of the affected account, named or not, and the account cannot be closed
(409 `ACCOUNT_LOCKED`; gRPC `FailedPrecondition`). The lock is read from the case, so closing the
case ends it: carry out the separation's changes first, then close. A change the
separation needs is marked on its line (`line_changes`, SURVIVOR and IN_CARE
lines only); once the survivor is VERIFIED it passes the account lock and the
line's own lock. The PIN, account number and ZIP of a port-out are still checked.
The recorded reason is the neutral `ACCOUNT_LOCKED`: an agent who asks is told
only to refer the caller to the handler.

**Deadline alert.** Every hour, a case due within 24 hours or overdue
(`at_risk`) is logged as P1 with `alert=SAFE_CONNECTIONS_DEADLINE`, the tenant
and the case id. Nothing forwards log alerts to a person yet.

`customer:safe-connections:manage` must be granted by name to the handler's
role. Unlike every other scope here, a tenant or platform admin does not have it
and no wildcard (`*`, `customer:*`) grants it: being an administrator is not
being the trained handler the rule requires. Without it every case and hold
route answers 403.
The case record holds no names, contact details or documents (ZN-ADR-013), and
no PII vault is implemented yet, so those stay with the handler outside
ZoikoNex until one is. `due_at` is close of business (17:00 America/New_York)
on the second business day after receipt, then after completion; weekends are
skipped. The company has not named its time zone or holidays, so the earliest
US close of business is used and no holiday is skipped: the deadline is never
later than the rule allows. Submitted detail (the checklist and the lines) is
disposed of 90 days after receipt by an hourly sweep, even when the Evidence
Ledger is down; the status, dates, authentication result and outcome stay.
Once a legitimate law enforcement request is received the detail may be kept
longer (64.6401(d)(2)). The rule sets no end, so `retain_until` is required: the
sweep disposes of the detail on that date, or within the hour if retention is
ended after the 90 days.
Nothing is published as an event.

---

## 5. Error handling — one consistent envelope

Every non-2xx response is shaped like this:

```json
{
  "code": "INVALID_INPUT",
  "message": "invalid name: a person needs first_name and last_name",
  "details": {},
  "correlation_id": "f1e2d3c4-…",
  "retryable": false
}
```

Branch on **`code`**, show **`message`**, log **`correlation_id`**, auto-retry only
when **`retryable: true`**.

| HTTP | `code` | What the frontend should do |
|---|---|---|
| 400 | `INVALID_INPUT` | Fix the request — bad JSON, missing required field, bad action. |
| 401 | `UNAUTHORIZED` | Token missing/expired/invalid → re-mint from identity. |
| 404 | `INVALID_INPUT` | Resource doesn't exist (the body's `message` says which). |
| 422 | `INVALID_INPUT` | Invalid **lifecycle transition** (e.g. ACTIVATE from a non-PENDING_KYC state). Don't retry; refetch state. |
| 409 | `KYC_NOT_APPROVED` | `ACTIVATE` refused: the customer's latest KYC case (custmr-lfc-kyc) is missing, not `APPROVED`, or expired. Approve KYC first. |
| 503 | `KYC_CHECK_UNAVAILABLE` | `ACTIVATE` refused because KYC status could not be checked (KYC service down, `KYC_URL` unset, or the caller's token lacks the `kyc` scope). Safe to retry. |
| 500 | `INTERNAL_ERROR` | Transient (`retryable:true`) — retry with backoff, then surface. |

---

## 6. Endpoint matrix

All routes require `Authorization: Bearer <token>` (tenant from claims).
`{id}` path params and `party_id`/`customer_id`/`parent_account_id`/`pii_token`
in bodies must be **UUIDs**.

| Method & Path | Body | Success |
|---|---|---|
| `GET /health` | – | 200 `{status:"ok"}` (public) |
| `GET /swagger` · `GET /swagger/openapi.yaml` | – | 200 (public) |
| `POST /v1/parties` | `{party_type, first_name, middle_name?, last_name, data_residency_region?, jurisdiction_code?}`; not INDIVIDUAL: `legal_name` instead of the names | 201 / 400 / 503 `VAULT_UNAVAILABLE` |
| `GET /v1/parties/{id}` | – | 200 / 404 |
| `PATCH /v1/parties/{id}` | the names, all of them | 200 / 400 / 404 / 410 `ERASED` / 503 `VAULT_UNAVAILABLE` |
| `POST /v1/customers` | `{party_id, customer_type, segment?}` | 201 |
| `GET /v1/customers` | – | 200 `{customers:[…], total}` (tenant-scoped, no pagination/filters) |
| `GET /v1/customers/{id}` | – | 200 / 404 |
| `PATCH /v1/customers/{id}` | `{action, reason?}` | 200 / 422 |
| `GET /v1/customers/{id}/accounts` | – | 200 `{accounts:[…]}` |
| `GET /v1/privacy-requests` | – | 200 `{requests:[…]}`: the tenant's requests that are not finished, first due first, 200 at most. Scope `customer:privacy:manage` |
| `GET /v1/customers/{id}/privacy-requests` | – | 200 `{requests, legal_holds, second_person_required, identity_checked, may_approve}`. The steps below answer the same, except `/copy`. Scope `customer:privacy:manage` |
| `POST /v1/customers/{id}/privacy-requests` | `{kind, received_on?}` | 201 / 409 `ALREADY_OPEN` / 410 `ERASED`. `kind` EXPORT or ERASE |
| `POST …/privacy-requests/{request}/verify` | – | 200 / 409 `NOT_VERIFIED`: the caller has no open identity check of this customer made with a code or PIN |
| `POST …/privacy-requests/{request}/copy` | – | 200 `{sections:[{title, columns, rows}], not_included, missing, newest_only}`, plain text values / 409 `NOT_VERIFIED` |
| `POST …/privacy-requests/{request}/close` | `{status, refusal?, note}` | 200 / 409 `NO_COPY`, `COPY_INCOMPLETE` or `CONFLICT`. `status` DONE, REFUSED (with `refusal` NOT_VERIFIED, MUST_KEEP or OTHER) or WITHDRAWN |
| `POST …/privacy-requests/{request}/erase` | – | 200 / 403 `SECOND_PERSON_REQUIRED` / 409 `NOT_VERIFIED`, `LEGAL_HOLD`, `LINES_ON`, `BILL_NOT_PAID`, `TOO_MANY` or `SHARED_PARTY` / 503 `NOT_READABLE`, `VAULT_UNAVAILABLE` or `EVIDENCE_UNAVAILABLE`: nothing was marked erased, ask again. Scope `customer:privacy:approve` |
| `POST /v1/customers/{id}/legal-holds` | `{note}` | 201 / 409 `ALREADY_OPEN`. Scope `customer:privacy:approve` |
| `POST /v1/customers/{id}/legal-holds/{hold}/lift` | `{note}` | 200. Scope `customer:privacy:approve` |
| `PUT /v1/privacy-settings` | `{second_person_required}` | 200. Scope `customer:privacy:approve` |
| `POST /v1/customer-searches` | `{by, value}` | 200 `{customers:[…], more}`, 20 at most / 429 `TOO_MANY_SEARCHES` (30 a minute for one person) / 503 `SEARCH_UNAVAILABLE`: a service it needs did not answer. `by`: NAME (whole words), EMAIL, PHONE (contact or line), ACCOUNT, CUSTOMER, SIM (ICCID), ORDER (id or website reference), BILL. Every search is kept in `customer.customer_searches` with who searched and the customers shown, never what was typed. Erased customers are not found. Scope `customer:search` |
| `GET /v1/customers/{id}/record` | – | 200 the customer page: `{check, masked_email, email_problem, has_line_pin, record}`. `record` is null until this member of staff's identity check of this customer passed; it then stays open for 30 minutes. It holds name, lines (SIM masked), plans, bills with what is owed, payments, orders, line requests, messages and, with `fraud:read`, fraud cases. `missing` names parts that could not be read. Every view is logged in `customer.record_views`. Scope `customer:record:read` |
| `POST …/record/send-code` | – | 200 the page / 409 `NO_EMAIL`, `NEW_EMAIL`, `OWN_EMAIL` / 429 `TOO_SOON`. Emails a code to the confirmed address. Not when the email was replaced in the last 30 days, or was added in that time by the person who asks |
| `POST …/record/confirm-code`, `…/confirm-pin` | `{code}` or `{pin}` | 200 the page, open / 422 `WRONG_ANSWER` / 429 `TOO_MANY_WRONG`: 5 wrong answers in an hour for one customer, from all staff together. The PIN is that of any line of the customer, except one that the person who asks set in the last 30 days |
| `POST …/record/open-without-check` | `{reason}` | 200 the page, open / 403. For work without the customer present. Scope `customer:record:without-check` as well |
| `POST …/record/close` | – | 200 the page, closed |
| `POST …/record/line-usage` | `{sim_id}` | 200 `{read_at, buckets[{category, scope, limit, used, remaining: {amount, unit}, blocked, expires_at?}]}`: what the carrier counts on the line now, in its own units, on an open check. For answering the customer; nothing is charged from it. `409 NOT_POSSIBLE` (not in service) / `503 USAGE_UNAVAILABLE` |
| `POST …/record/line-quote` | `{sim_id, product_id?, price_rule_id?}` | 200 `{plan, new_plan, suspended_for_missed_payment}`: the line's plan in billing, and the new monthly price before tax. Scope `customer:line:change` as well, on an open check |
| `POST …/record/line-actions` | `{request_key, sim_id, kind, reason, new_sim_type?, new_iccid?, postal_code? (CHANGE_NUMBER), product_id?, price_rule_id?, told_monthly_minor_units?, told_currency_code?}` | 200 the page; `line_actions` shows how the change stands / 409 `CHECK_ENDED`, `CUSTOMER_NEEDED` (a new SIM, plan or number after opening without the customer), `NOT_POSSIBLE` with the reason, also when the price is no longer what the customer was told. Same scopes |
| `POST …/record/shipments` | `{request_key, address_id, reason}` | 200 the page; a SIM card is asked for, to a saved address / 409 `CHECK_ENDED`, `CUSTOMER_NEEDED`, `NO_ADDRESS`. Same scopes as line-actions. Nothing is charged |
| `POST /v1/customers/{id}/shipping-label` | `{shipment_id}` | 200 `{name, address_line_1, address_line_2, city, state, postal_code, country_code}`, `no-store` / 409 `NOT_TO_PACK`, `NO_ADDRESS`. Scope `order:sim-inventory`, no identity check: only for a parcel that waits to be packed, and each reading is recorded (`customer.address.read_for_shipment.v1`) |
| `POST …/record/esim-code` | `{sim_id}` | 200 `{media_type, image_base64}`, `no-store` / 409 `CHECK_ENDED`, `CUSTOMER_NEEDED`, `NOT_POSSIBLE` / 503 `CODE_UNAVAILABLE`. Same scopes as line-actions. Each request is recorded |
| `POST …/record/line-actions/{action}/close` | `{reason}` | 200 the page. For a change the carrier never answered clearly. Same scopes |
| `GET /v1/customers/{id}/contact-details` | – | 200 `{contact_methods:[…], addresses:[…]}`, masked, earlier ones included (`status` ACTIVE, REPLACED, ERASED). Scope `customer:contact:read` |
| `POST /v1/customers/{id}/contact-methods` | `{contact_type, value}` | 201 / 409 `CONFLICT` one of this type exists / 409 `NOTICE_REQUIRED` / 410 `ERASED`. `contact_type` EMAIL, MOBILE, PHONE or WHATSAPP; numbers as `+16465550100`. Scope `customer:contact:manage` |
| `POST /v1/customers/{id}/contact-methods/{contact_method_id}/replace` | `{contact_type, value, version}` | 201 the new one, not verified / 409. Same scope |
| `POST /v1/customers/{id}/contact-methods/{contact_method_id}/send-code` | – | 200 `{status:"SENT"}` / 429 `TOO_SOON` (one a minute) / 503 `EMAIL_NOT_SENT`. Emails an 8-digit code, good for 15 minutes and 5 tries. Same scope |
| `POST /v1/customers/{id}/contact-methods/{contact_method_id}/verify` | `{code}` | 200 `{status:"VERIFIED"}` / 422 `WRONG_CODE`. Same scope |
| `POST /v1/customers/{id}/addresses` | `{address_type, address_line_1, address_line_2?, city, state, postal_code, country_code}` | 201 / 409, as for contacts. A US address needs a two-letter state and a ZIP code. Same scope |
| `POST /v1/customers/{id}/addresses/{address_id}/replace` | the same with `version` | 201 / 409. Same scope |
| `GET /v1/consent-terms` | – | 200 `{seller, documents}`: the terms of the token's brand that apply today, by `TERMS`, `PRIVACY_NOTICE`, `REFUND_POLICY`, `ACCEPTABLE_USE` / 503 `TERMS_UNAVAILABLE`. Scope `customer:contact:read` |
| `GET /v1/customers/{id}/consents` | – | 200 `{terms, outstanding, records, language}`, newest first. `outstanding`: documents in use whose version the customer has no record of. `terms` is null when they cannot be read. Scope `customer:contact:read` |
| `POST /v1/customers/{id}/consents` | `{how, proof?, choices: [{topic, action, version?}]}` | 201 `{records}` / 409 `TERMS_CHANGED` / 410 / 503. See Consent below. Scope `customer:contact:manage` |
| `POST /v1/customers/{id}/language` | `{language}`: such as `es-US`, or `""` for the brand's own | 200 / 400 / 410 / 503. Messages use it as soon as the brand has an approved wording in it, and the brand's language until then. Scope `customer:contact:manage` |
| `POST /v1/accounts` | `{customer_id, account_number, account_type, currency_code?, credit_limit_minor_units?, credit_limit_currency_code?, parent_account_id?, jurisdiction_code?, data_residency_region?}` | 201 / 404 `CUSTOMER_NOT_FOUND` / 422 `JURISDICTION_REQUIRED` |
| `GET /v1/accounts/{id}` | `?brand_id` (optional) | 200 / 404, also when `brand_id` is given and the account is of another brand (`ACCOUNT_OF_ANOTHER_BRAND`). The account's brand itself is not returned |
| `PATCH /v1/accounts/{id}` | `{action, reason?}` | 200 / 409 `ACCOUNT_LOCKED` (`CLOSE` only: the account is locked for now) / 422 |
| `POST /v1/accounts/{id}/line-protections` | `{msisdn, pin?, port_out_lock?: {locked, reason}, sim_change_lock?: {locked, reason}}` | 201 / 404 account / 409 number already protected. Scope `customer:line-protection:manage`. A lock turned on here also needs `customer:line-protection:lock` |
| `GET /v1/accounts/{id}/line-protections` | – | 200 `{data:[…]}`. Scope `customer:line-protection:read` |
| `GET /v1/line-protections/{id}` | – | 200 / 404. Scope `customer:line-protection:read` |
| `PATCH /v1/line-protections/{id}` | `{version, pin?, port_out_lock?, sim_change_lock?}` | 200 / 409 stale version. Turning a lock on needs `customer:line-protection:lock`, turning one off `customer:line-protection:unlock`, a new PIN `customer:line-protection:manage`; all that apply are required (403 names the missing one) |
| `POST /v1/line-protections/{id}/alert-holds` | `{case_ref?}` | 201 hold / 404 line / 409 already held / 503 not recorded in the Evidence Ledger. Withholds every ordinary SIM-change and port-out alert (SMS and email) on the line, so a line separation is never announced to an alleged abuser (Safe Connections, 47 CFR Part 64 Subpart II). `case_ref` is an opaque reference (letters, digits, `-`, `_`, at most 64), never personal data. Scope `customer:safe-connections:manage` |
| `GET /v1/line-protections/{id}/alert-holds` | | 200 `{data[hold]}`: `hold_id`, `reason_code` SAFE_CONNECTIONS, `case_ref`, `status` ACTIVE or RELEASED, `placed_at`/`by`, `released_at`/`by`, `release_note`, `version`. Scope `customer:safe-connections:manage`; `customer:line-protection:read` does not show holds |
| `POST /v1/line-alert-holds/{id}/release` | `{version, note}` | 200 hold / 409 stale version or already released. Alerts resume for the line. Scope `customer:safe-connections:manage` |
| `POST /v1/safe-connections-cases` | `{account_id?, lines: [{msisdn, role}], checklist, auth_status?, auth_method?, received_at?}` | 201 case. Records a line separation request (47 CFR 64.6401). `role` SURVIVOR, IN_CARE or ABUSER. Every named line that is a protected line gets an alert hold in the same transaction. `checklist` says whether each element of a complete request was provided, never the element: `relief_requested`, `names_provided`, `contact_method` (PHONE_CALL, SMS, EMAIL, MAIL, IN_PERSON), `contact_language`, `represented`, `representative_info_provided`, `in_care_affidavit`, `evidence_type` (PROFESSIONAL_AFFIDAVIT, POLICE_REPORT, STATEMENT_TO_COURT, CHARGING_DOCUMENT, PROTECTIVE_ORDER, MILITARY_PROTECTIVE_ORDER, OTHER_OFFICIAL_RECORD). 400 / 503 not recorded in the Evidence Ledger. Scope `customer:safe-connections:manage` |
| `GET /v1/safe-connections-cases` | `?status=OPEN` (default) or `CLOSED`, `?page_size` (max 200) | 200 `{data[case]}`: open cases, nearest `due_at` first; or closed cases not yet disposed of, most recently closed first. A case carries `status` (RECEIVED, COMPLETE, SEPARATED, NOT_FEASIBLE, REJECTED, WITHDRAWN), `missing` (what a complete request still lacks), `due_at`, `overdue`, the notices sent, `dispose_after` and `disposed_at`. Scope `customer:safe-connections:manage` |
| `GET /v1/safe-connections-cases/{id}` | | 200 case / 404. Scope `customer:safe-connections:manage` |
| `PATCH /v1/safe-connections-cases/{id}` | `{version, checklist?, auth_status?, auth_method?, line_changes?: [{msisdn, sim_change_requested, port_out_requested, cancellation_requested}]}` | 200 case / 409 stale, closed or disposed. `auth_status` PENDING, VERIFIED or FAILED; `auth_method` ACCOUNT_HOLDER_STANDARD or LINE_USER_CHECK (64.6402(b)). A case becomes COMPLETE once nothing is missing, and `due_at` then moves to two business days after completion. Scope `customer:safe-connections:manage` |
| `POST /v1/safe-connections-cases/{id}/notices` | `{version, kind, sent_at?}` | 200 case. Records that a notice was given by the means and in the language the survivor chose: `SUBMISSION` (64.6402(c)(1)), `OUTCOME` (after closing), `FORMAL_NOTICE_DATE` (64.6402(g)). Once per kind. Scope `customer:safe-connections:manage` |
| `POST /v1/safe-connections-cases/{id}/close` | `{version, outcome, reason?, alternatives_offered?}` | 200 case / 409. `SEPARATED` needs a COMPLETE case and a VERIFIED survivor. `NOT_FEASIBLE` (reason TECHNICAL or OPERATIONAL) and `REJECTED` (INCOMPLETE, SUSPECTED_FRAUD or AUTHENTICATION_FAILED) need `alternatives_offered` true (64.6402(d), (e)). `WITHDRAWN` needs nothing. Closing does not release the line holds. Scope `customer:safe-connections:manage` |
| `POST /v1/safe-connections-cases/{id}/retention` | `{version, request_ref, retain_until}` | 200 case / 400 / 409 stale or disposed. Keeps the detail past 90 days for a law enforcement request. `request_ref` is an opaque reference (letters, digits, `-`, `_`, at most 64), never personal data; `retain_until` must be after `dispose_after`. Call again to change the date. Scope `customer:safe-connections:manage` |
| `POST /v1/safe-connections-cases/{id}/retention/end` | `{version}` | 200 case / 409 not being kept, stale or disposed. Back to the 90-day disposal. Scope `customer:safe-connections:manage` |
| `GET /v1/protection-requests?review_status=OPEN` | – | 200 `{data:[…]}`: held port-out and SIM-change requests waiting for an agent. Scope `customer:line-protection:read` |
| `GET /v1/protection-requests/summary?type=SIM_CHANGE|PORT_OUT&from=&to=` | – | 200 `{request_type, received, by_code, by_reason, request_ids}` for requests recorded in `[from, to)` (RFC 3339). Scope `customer:line-protection:read` |
| `POST /v1/protection-measures` | `{name, description, applies_to: SIM_CHANGE|PORT_OUT|BOTH, deployed_at, brand_id?}` | 201. Scope `customer:line-protection:manage` |
| `GET /v1/protection-measures[?from=&to=]` | – | 200 `{data:[…]}`: measures in effect at any time in the period, or all. Scope `customer:line-protection:read` |
| `POST /v1/protection-measures/{id}/retire` | `{version, retired_at, reason}` | 200 / 409 already retired or stale version. Scope `customer:line-protection:manage` |
| `POST /v1/protection-requests/{id}/resolve` | `{note}` | 200 / 409 not open. Scope `customer:line-protection:manage` |
| `POST /v1/port-out-validations` | `{connector_id?, msisdn, account_number, pin, zip, name}` | 200 `{code, reason, review_status}`. **Service only**: platform machine token with scope `platform:port-out:validate` and `X-Tenant-ID` |
| `POST /v1/sim-change-checks` | `{connector_id?, msisdn}` | 200 `{code: ALLOWED|DENIED, reason, review_status}`. **Service only**: scope `platform:sim-change:check` and `X-Tenant-ID` |
| `POST /v1/line-cancellation-checks` | `{connector_id?, msisdn}` | As `sim-change-checks`, for cancelling a line. Same scope |
| `POST /v1/line-cancellation-checks/{id}/confirm` | – | The recheck right before the carrier call, as for a SIM change. Same scope |
| `POST /v1/line-alert-contact-lookups` | `{msisdn}` | 200 `{email}`: the verified email of the customer holding the active protected line (primary first), for the email fallback of an undelivered SMS alert (D08 A3.3). 404 `NO_ALERT_CONTACT` when there is none, the customer was erased, or the line has a Safe Connections hold. **Service only**: scope `platform:line-alert:contact`. The number is in the body so it is not written to access logs |
| `POST /v1/line-alert-hold-checks` | `{msisdn}` | 200 `{withhold}`: true when any protected line with this number has an active Safe Connections hold; the alert sender then sends nothing about it. Says only yes or no. **Service only**: scope `platform:line-alert:contact` |
| `POST /v1/account-hold-checks` | `{account_id}` | 200 `{held}`: true when the account must not be suspended or cancelled for a missed payment. Says only yes or no; show it to staff as "under review" and nothing more. **Service only**: scope `platform:account:hold-check` |

### Allowed enum values
- `party_type`: `INDIVIDUAL`, `BUSINESS`, `GOVERNMENT`, `PARTNER`, `RESELLER`
- `customer_type`: `RETAIL`, `ENTERPRISE`, `WHOLESALE`, `PARTNER`, `GOVERNMENT`
- `account_type`: `RETAIL`, `ENTERPRISE`, `WHOLESALE`, `PARTNER`, `GOVERNMENT`, `DEPARTMENT`
- Customer `action`: `SUBMIT_KYC`, `ACTIVATE`, `SUSPEND`, `TERMINATE`
- Account `action`: `ACTIVATE`, `SUSPEND`, `CLOSE`

### State machines (why you get a 422)
- **Customer lifecycle:** `DRAFT → PENDING_KYC → ACTIVE → SUSPENDED ⇄ ACTIVE`, any → `TERMINATED`. `SUBMIT_KYC` only from `DRAFT`; `ACTIVATE` only from `PENDING_KYC`. `ACTIVATE` also requires a current **approved KYC case** for the customer in custmr-lfc-kyc; the case ID is recorded as the activation's evidence. The check runs with the caller's own token, so the caller needs the `kyc` scope (or tenant admin).
- **Account status:** `CREATED → ACTIVE → SUSPENDED ⇄ ACTIVE`, any → `CLOSED`. A freshly created account is `CREATED` — `ACTIVATE` it before `SUSPEND`.

---

## 7. CORS

The server allows origins from `ALLOWED_ORIGINS` (default **`http://localhost:3000`**).
If your dev server runs elsewhere, set:

```
ALLOWED_ORIGINS=http://localhost:3000,http://localhost:5173
```

Credentials are allowed and the allowed request headers include `Authorization,
Content-Type, X-Correlation-ID`. Preflight (`OPTIONS`) is handled automatically.

---

## 8. Gotchas / things that will surprise you

1. **No `X-Tenant-ID` header.** Tenant is bound to the JWT. Unlike identity-tenancy,
   sending the header does nothing.
2. **You need identity-tenancy running** for any authed call — customer-account
   fetches its JWKS to verify tokens. If `IDENTITY_JWKS_URL` is unset, the backend
   falls back to a local dev key and identity tokens will **not** verify (401).
3. **Tokens die on identity restart** (its signing key is regenerated). Re-mint.
4. **PII never appears in responses** — only `pii_token`. Resolve names via the vault.
5. **Money is integer minor units** — dividing/formatting is a display-only concern.
6. **404s arrive as `INVALID_INPUT`** with a "not found" message, not a `NOT_FOUND`
   code — branch on the HTTP status, not just `code`.
7. **Invalid lifecycle actions return 422**, not 400 — the request was well-formed
   but illegal for the current state.

---

## 9. Smoke-test before you start

```bash
cd services/customer-account
# both services must be up; customer-account needs the JWKS URL
( cd ../identity-tenancy && go run ./cmd/server & )
IDENTITY_JWKS_URL=http://localhost:8080/oauth/v1/jwks go run ./cmd/server &
go run ./seed                       # production-shaped seed data
bash ./scripts/smoke_test.sh        # expect: ✔ All N endpoint checks passed.
```

Seeded data to read immediately: customer `cc000001-0000-4000-8000-000000000001`
(retail, ACTIVE). Full list in [`seed/SEED.md`](seed/SEED.md).

## Consent

What a customer agreed to is only ever added; the newest record of a topic counts. It stays after the customer's details are erased.

- `how`: `IN_PERSON`, `PHONE`, `PAPER`, `EMAIL`. `proof` says where the proof is kept (a form or recording number), without personal details. It is needed for every `AGREED` that was not in person.
- A document needs the `version` shown to the customer, and it must be the one in use, or the answer is 409 `TERMS_CHANGED`. The server keeps its address, start date and the seller. `PRIVACY_NOTICE` is `GIVEN`; the others are `AGREED`.
- `MARKETING_EMAIL`, `MARKETING_TEXT`, `MARKETING_CALL` are `AGREED` or `REFUSED`; no record means no. Agreeing to texts or calls always needs `proof` (47 CFR 64.1200). Service and security messages do not depend on these.
- Activation does not check consent yet.
- No message kind sends offers, so no email has an unsubscribe link. The first offer kind must bring one that needs no sign-in and records `MARKETING_EMAIL` as `REFUSED` (15 U.S.C. 7704).

## Privacy requests

A customer asks for a copy of their data or for its erasure. A request is due 28 days after it was received, which is inside the month of GDPR Article 12(3) and the 45 days of the CCPA.

- Anyone with the scope can record a request. Nothing leaves or is erased until a member of staff checked the customer's identity with an emailed code or a line PIN. Opening the customer page without the customer does not count.
- **Copy:** name, contact details, addresses, accounts, lines, orders, plans, bills, payments, messages, consent and the words of support tickets. It never has the names or notes of staff. It says what is left out: usage records, identity documents, and safety, fraud and legal records. A copy with a part in `missing` cannot be closed as done. `newest_only` names lists that may be cut short (50 entries, 500 tickets; payments cover the 10 newest accounts).
- **Erasure:** needs `customer:privacy:approve` and, unless the tenant turned it off, another person than the one who recorded the request or checked the customer; a super admin may act alone. It is refused under a legal hold, while a line is not turned off, and while a bill is unpaid. If the customer ever had a line, the request then stays `CARRIER` until someone records that the carrier was asked.
- Kept after erasure, without the details: bills, payments, tax and account records, consent and evidence. Not erased here: KYC documents and the contact details of public fraud reports.
- A finished request and a lifted hold cannot be changed (database triggers). Notes and hold reasons stay out of events and the Evidence Ledger.

**Lesson (2026-12-30), events without a name:** customer, party and account events already carry their full name, and the outbox only knew short ones, so they went out as `customer.unknown.event.v1`. Full names now pass through. Quick check: `TestPrivacyRequests`.

## Account jurisdiction

Every account has a `jurisdiction_code`, and billing taxes invoices by it. When `POST /v1/accounts` omits `jurisdiction_code` or `data_residency_region`, the account inherits them from the customer's party (where they are captured at onboarding), then from the customer record. If no jurisdiction is found the request is refused with `422 JURISDICTION_REQUIRED`; it is never assumed. Account responses include `jurisdiction_code` and `data_residency_region`.

## Line protection (D08, backend #196)

Each US wireless line can have one line protection: the transfer PIN (stored only
as a bcrypt hash, never returned), the **port-out lock** and the **SIM-change lock**.
The two locks are independent and free; the customer chooses them, they are never
set for everyone. Changing either lock needs a `reason`; who and when are recorded.

### Port-out validation

When another carrier asks for one of our numbers, the MVNO-C host asks
integration-ecosystem, which asks `POST /v1/port-out-validations` here:

| Situation | Code | Agent queue |
|---|---|---|
| Number has no line protection here (for example a line still in BeQuick) | `6H` hold, the carrier retries | OPEN |
| Line has no transfer PIN yet | `6H` hold | OPEN |
| 5 refused credential checks for the number in 24 h | `6H` hold | OPEN |
| Account closed | `6D` | – |
| Port-out lock on (wins over correct details) | `6P` | – |
| Account number wrong or missing | `8A` | – |
| PIN wrong or missing | `8C` | – |
| We hold a ZIP and the carrier's differs or is missing (first 5 digits) | `8D` | – |
| Everything matches | `7A` released | – |

The ZIP is the account holder's primary BILLING address, else any primary address.

### SIM-change check

Before integration-ecosystem sends a SIM change to a carrier it asks
`POST /v1/sim-change-checks`. Only `ALLOWED` lets it through:

| Situation | Code | Agent queue |
|---|---|---|
| SIM-change lock off | `ALLOWED` | – |
| SIM-change lock on | `DENIED` (`SIM_CHANGE_LOCKED`) | – |
| The whole account is locked for now | `DENIED` (`ACCOUNT_LOCKED`); a port-out is answered `6P` with the same reason | – |
| Account closed | `DENIED` | – |
| Number has no line protection here | `DENIED` (`LINE_NOT_REGISTERED`): it cannot be shown to be unlocked | OPEN |

**Recheck right before the send (D08 A4).** Between the check and the carrier
call, integration-ecosystem logs in to the carrier, which can take seconds; a
lock turned on in that time must still stop the change. The check returns a
`request_id`, and integration-ecosystem calls
`POST /v1/sim-change-checks/{request_id}/confirm` immediately before each send
(again before a resend after a new login). The same rules apply again, plus
`DENIED` (`PROTECTION_CHANGED`) when the line's protection was replaced in
between. Only `ALLOWED` lets the change go. The latest recheck is stored on the
request (`confirmed_at`, `confirm_code`, `confirm_reason`) beside the first
answer, and every recheck is in the Evidence Ledger. Only an allowed SIM-change
check can be confirmed (409 otherwise).

### Line cancellation check

Before integration-ecosystem cancels a line at a carrier it asks
`POST /v1/line-cancellation-checks`, then `/{request_id}/confirm` right before the
send, in the same two steps. Only the account lock refuses a cancellation; the
customer's port-out and SIM-change locks do not.

| Situation | Code | Agent queue |
|---|---|---|
| Account not locked (a closed account included) | `ALLOWED` | – |
| Account locked | `DENIED` (`ACCOUNT_LOCKED`) | – |
| Account locked, but this cancellation is part of the separation of a verified survivor | `ALLOWED` | – |
| Number has no line protection here, no account of the tenant is locked | `ALLOWED`: there is no lock it could be under | – |
| Number has no line protection here, some account of the tenant is locked | `DENIED` (`LINE_NOT_REGISTERED`): it cannot be shown to be on another account | OPEN |

These requests are recorded as `LINE_CANCELLATION` and are not counted in the FCC
SIM-change record.

### Both

- **Evidence (D08 A6).** Every answer, lock change, PIN change, resolution and
  measure is appended to the Evidence Ledger in the same transaction, and its
  `evidence_id` is stored on the row and carried on the event (`evidence_id`).
  If the ledger is not configured (`EVIDENCE_LEDGER_GRPC_ADDR`) or refuses, the
  change is not made: 503 `EVIDENCE_UNAVAILABLE`, so a port-out is held and a SIM
  change refused, like any other failure to record.

- Every request is recorded in `protection_requests`. A held one publishes
  `customer.protection_request.held.v1` (the agent alert); others publish
  `customer.protection_request.answered.v1`. Events carry only the last four digits
  of the number, never the PIN or account number.
- If the answer cannot be recorded the route fails, and the caller holds the
  port-out or refuses the SIM change: nothing is released or changed without a record.
- An agent works the OPEN queue: verify the customer, register or fix the line's
  protection, then resolve the request with a note. A held port-out is answered from
  the protection on the carrier's next retry; a refused SIM change must be sent again.
- PINs are 4 to 15 digits, not one digit repeated.
### FCC SIM-change record (47 CFR 64.2010(h)(8))

- `GET /v1/protection-requests/summary` gives the requests received and how each was
  answered, with the ids counted. Carrier outcomes come from integration-ecosystem
  and fraud figures from fraud-risk; reporting-regulatory puts them together.
- `protection-measures` is the history of measures deployed and the dates they
  changed. It holds only what an authorised person records: nothing is pre-filled.
  A measure is retired with a date and reason, never edited or deleted.

- Not built here (rest of #196): customer self-service journeys with step-up checks,
  alerts to the customer on every request, Safe Connections route, fraud metrics.

## Messages to customers

Each brand has its own sender and wording, and every message is logged. billing-invoice
asks for `BILL_READY` and `CREDIT_NOTE`, support tickets for `TICKET_REPLY`, dunning-collections-disputes for the others:

| Kind | When | Fields the wording must use |
|---|---|---|
| `BILL_READY` | a bill was issued; its PDF is attached | `brand_name`, `invoice_number`, `bill_total`, `due_on` |
| `CREDIT_NOTE` | a credit note was made; its PDF is attached | `brand_name`, `note_number`, `credit_total`, `invoice_number` |
| `PAYMENT_WARNING` | before a line may be suspended | `brand_name`, `invoice_number`, `amount_due`, `suspend_on` |
| `LINE_SUSPENDED` | the line was suspended | `brand_name`, `invoice_number`, `amount_due`, `cancel_on` |
| `LINE_RESTORED` | the line works again | `brand_name`, `invoice_number` |
| `LINE_CANCELLED` | the line was cancelled | `brand_name`, `invoice_number`, `amount_due` |
| `TICKET_REPLY` | staff answered a support ticket | `brand_name`, `ticket_number`, `reply` (in the body only) |

Set up once per brand, in this order. The platform ships no wording: until these are
done, messages are logged as `NOT_SENT` with the reason, and no line is suspended.

1. `POST /v1/message-settings`: the sender name the customer sees and the address where
   the brand reads replies. The customer must see the brand, so use the brand's name
   there, not the contracting company's.
2. `POST /v1/message-settings/send-code`, then `/confirm` with the code from that mailbox.
3. For each kind: `POST /v1/message-templates`, look at `preview`, `/test` (emails you an
   example), then `/approve`.

| Route | Body | Answer |
|---|---|---|
| `GET /v1/message-kinds` | | `{message_kinds}` with the fields of each. |
| `GET /v1/message-settings?brand_id=` | | The sender. `verified_at` is empty until confirmed. |
| `POST /v1/message-settings` | `{brand_id, sender_name, reply_address, send_from_reply_address, locale, second_person_required, reason, version}` | The sender. `version` is the one you read, 0 for the first. A new address must be confirmed again. |
| `POST /v1/message-settings/send-code`, `/confirm` | `{brand_id}`, `{brand_id, code}` | `429 TOO_SOON`, `422 WRONG_CODE`, `503 EMAIL_NOT_SENT`. |
| `GET /v1/message-templates?brand_id=&kind=&status=&limit=&offset=` | | `{message_templates, count}`, newest version first. |
| `POST /v1/message-templates` | `{brand_id, kind, locale, subject, body}` | 201, a `DRAFT` with the next version number. Fields are written `{{invoice_number}}`; a missing or unknown one is `400`. Plain text; an empty line starts a paragraph. |
| `GET /v1/message-templates/{id}` | | The wording with a `preview` in example facts. |
| `POST /v1/message-templates/{id}/test` | | Emails the example to you and nobody else. |
| `POST /v1/message-templates/{id}/approve` | `{reason?}` | In force; the version before it becomes `REPLACED`. `409` if not tested, `403 SECOND_PERSON_REQUIRED`. |
| `POST /v1/message-templates/{id}/reject`, `/withdraw` | `{reason}` | A withdrawn wording leaves the kind with none: nothing is sent. |
| `GET /v1/messages?brand_id=&account_id=&kind=&status=&limit=&offset=` | | `{messages, count}`, newest first. |
| `GET /v1/messages/{id}` | | One message: its `text` as sent and every try. |
| `POST /v1/messages/{id}/resend` | `{reason}` | Queued again. `409` if it is on its way or may not be sent. |
| `POST /v1/message-requests` | `{brand_id, account_id, kind, reference, facts}` | **Service only**, scope `platform:message:send`: `{message_id, status, reason, accepted_at}`. Asking again with the same `reference` is safe. |

Permissions: `customer:message:read`, `:resend`, `customer:message-template:write` (also
the test), `:approve`, and `customer:message-settings:manage`. The settings hold the
second-person rule, so do not give that permission to people who write or approve
wording. Every change needs a signed-in person. A super admin names the tenant in
`X-Tenant-ID` and approves alone.

| Status | Meaning |
|---|---|
| `QUEUED`, `SENDING` | Waiting, or being sent now. |
| `ACCEPTED` | The mail server took it. Show it as "sent", **never as "delivered"**: nothing tells us it arrived. |
| `NOT_SENT` | Something stands in the way: `SENDER_NOT_READY`, `NO_APPROVED_WORDING`, `NO_VERIFIED_EMAIL`, `CUSTOMER_ERASED`, `UNDER_REVIEW`, `MAIL_SERVER_NOT_SET`, `BILL_NOT_AVAILABLE`. It goes when the service asks again and the cause is gone. |
| `FAILED` | Refused by the mail server, or five tries over about nine hours failed. A person resends it. |
| `UNKNOWN` | The connection broke at the end, so it may have been sent. It is not sent again by itself. |

- `CREDIT_NOTE` needs `facts.bill_id` and `facts.note_id`; its PDF follows the same rules as
  a bill's, with `GET /v1/issued-bills/{id}/credit-notes/{note_id}/pdf`.
- `BILL_READY` needs `facts.bill_id`. The PDF is read from billing-invoice
  (`GET /v1/issued-bills/{id}/pdf`) at each try and is not kept here. The message never
  leaves without it: `BILL_PDF_UNAVAILABLE` is tried again, `BILL_NOT_AVAILABLE` means the
  bill was cancelled. The test email of this wording has no PDF.
- Alert `CUSTOMER_MESSAGE_NOT_SENT` in the log means a message is `FAILED` or `UNKNOWN`.
- `UNDER_REVIEW` is all that is ever shown for a Safe Connections case or hold. Do not add
  an explanation in the console.
- These are messages about the customer's own service, so a marketing choice does not stop
  them. There is no marketing kind.
- The log keeps a masked address only. Erasing a customer clears it.
- `send_from_reply_address`: false sends from the platform's address under the brand's
  name, with replies going to the brand. Set it to true only when the mail server may send
  for the brand's domain; the code email goes the same way, so it shows whether that works.
- Screen: tenant console, Customer Messages. Not built: text messages and a language per customer. The SIM-change and
  port-out alerts are sent and logged by integration-ecosystem, not here.

**Lesson (2026-12-29), a message accepted by the mail server could be reported as failed:**
the shared mailer returned an error when only the goodbye after sending failed. With
retries the customer would have received the same message twice. The mailer now counts a
message as sent once the server accepts it, and tells "refused" from "not known". Quick
check: `go test ./mailer` in `packages/platform`.

**Lesson (2026-12-29), tests that work a queue must not share a database:** two running at
once took each other's messages. CI runs them one by one (`-p 1`); locally use one scratch
database each.

## Support tickets

Closure item 16, TMF621. One place for what customers ask, with who works on it and by when.

| Route | Body | Answer |
|---|---|---|
| `GET /v1/trouble-tickets?brand_id=&customer_id=&status=&queue=&assignee=&unassigned=&escalated=&ticket_number=&limit=&offset=` | | `{trouble_tickets, count}`. Unsolved first, then escalated, priority, newest. `status=OPEN_ONLY` leaves out solved and closed; `assignee=me` is the caller. |
| `POST /v1/trouble-tickets` | `{brand_id or customer_id, subject, body, channel, category, priority, queue?, protected?}` | 201 the ticket. `Idempotency-Key` required; the same key answers the first ticket. |
| `GET /v1/trouble-tickets/{id}` | | The ticket with its `entries`, `checked_until`, `mine`, `can_manage`. |
| `POST /v1/trouble-tickets/{id}/entries` | `{kind, channel?, body, protected?}` | 201 the ticket. `kind`: CUSTOMER (what they said), NOTE (staff only), ANSWER (told another way), REPLY (emailed). `Idempotency-Key` required. |
| `PATCH /v1/trouble-tickets/{id}` | `{action, ...}` | 200 the ticket / 409 `CONFLICT`, `CHECK_ENDED`. Actions below. |
| `GET`, `POST /v1/trouble-ticket-settings` | `{brand_id, queues, targets, reason, version}` | The brand's queues, and per priority `{answer_minutes, solve_minutes}`, 0 for none. |

| Action | Fields | |
|---|---|---|
| `TAKE`, `RELEASE` | | Taking an open ticket starts it. Someone else's: managers only. |
| `ASSIGN` | `assignee`, their sign-in email | Managers. |
| `SET_STATUS` | `status`, `reason` | OPEN to IN_PROGRESS, WAITING_CUSTOMER, SOLVED; SOLVED to IN_PROGRESS (opened again) or CLOSED, which is final. SOLVED needs a reason. |
| `PLACE` | `category?`, `priority?`, `queue?` | A new priority sets the targets again, counted from the opening. |
| `ESCALATE` | `reason` | |
| `LINK` | `customer_id`, or `order_id`, `line_id` | The customer once only. A line or order needs the open identity check and must be the customer's. |
| `REMOVE_WORDS` | `entry_id`, `reason` | Managers. The words are gone for good; who, when and why stay. An email that was sent cannot be taken back. |

Permissions: `customer:ticket:read`, `customer:ticket:write`, and `customer:ticket:manage`
(give to others, take words out, settings). The last does not include the first two.

- **Protected words.** A ticket is shown without the customer's identity check, so words with
  bill, call, usage or account details are sent with `protected: true`. They come back only
  while the reader's own check of that customer is open (`hidden: true` otherwise), and each
  such view is logged in `customer.record_views`. The subject is always shown: keep details out.
- **Safe Connections requests are never tickets.** There is no category for them on purpose.
  Use the restricted cases (3c), and never write about one in a ticket.
- **Card numbers** are refused in every text.
- **A reply** goes through the message sender above. If it cannot leave, the answer is
  `409 ... it cannot be sent now: REASON` and nothing is kept. `answered_at` counts an ANSWER,
  or a REPLY that did not fail. Email from customers does not come in by itself: their reply
  goes to the brand's reply address, and staff add it as CUSTOMER. That opens a waiting or
  solved ticket again.
- **Targets** are each brand's own; the platform ships none. They count every hour of the day.
  The time to solve stands still in WAITING_CUSTOMER and starts anew when a ticket is opened
  again. Every minute the service escalates tickets that missed one and logs
  `TICKET_TARGET_MISSED`. Nobody is notified yet: the console's bell is closure item 42.
- Entries never change. Erasing a customer takes the words out of their tickets and emailed
  replies. Events and the Evidence Ledger never carry the words.
- Screens: tenant console, Support Tickets, and a section on the customer page. Not built:
  files, incoming email and chat, a satisfaction score.
