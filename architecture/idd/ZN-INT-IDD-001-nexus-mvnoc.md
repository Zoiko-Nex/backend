# ZN-INT-IDD-001 — Nexus (MVNOC / T-Mobile MVNO Enablement Platform)

| Field | Value |
|---|---|
| **IDD reference** | `ZN-INT-IDD-001` |
| **IDD version** | `0.22.1` (DRAFT — not certified, not activatable) |
| **Provider** | MVNOC — `support@mvnoc.ai` |
| **Platform** | Nexus, the MVNO enablement layer over T-Mobile US |
| **Base URL** | `https://api.nexus.mvnoc.ai` |
| **Provider API version** | `v1` |
| **Connector type** | `MVNE_PLATFORM` |
| **Auth type** | `JWT_PASSWORD_GRANT` |
| **Owning domain** | Integration & Ecosystem (Domain 18) — adapter and transport only |
| **Consuming domains** | Order Management & Provisioning (4), Usage Ingestion & Mediation (6), Customer Lifecycle & KYC (5) |
| **Governing standard** | External Connectivity, Third-Party Integration & Data Exchange Engineering Standard |
| **Status** | DRAFT. Sections marked ⛔ are unverified and block certification. |

> **This is a subordinate document.** Per INT-GOV-002 it carries provider-specific
> detail only and never alters canonical ZoikoNex domain semantics. The v3.0
> locked baseline and accepted ADRs prevail over it.

### MVNOC's answers — 2026-10-21

MVNOC answered the open questions in writing and sent the T-Mobile GENS error
table and the Nexus Async Document v1.6. Each answer is folded into the section
it settles; in summary:

| # | Question | Answer | Where |
|---|---|---|---|
| 1 | Result-code contract | `GET /result_code/all_result_code_examples` has Nexus's codes; `GENS-xxxx` come straight from T-Mobile (table supplied) | §8 |
| 2 | `partnerTransactionId` | Not deduplicated; reusable; regenerated if absent. MVNOC recommends one per request | §6 |
| 3 | Long-running operations | Callbacks for activation, porting, roaming and more; partner supplies endpoints and whitelists MVNOC's source IPs | §7, Appendix A |
| 4 | Rate limits | Bulk ≤ 4 TPS; provisioning ≤ 20/hour per subscriber; calls 3–5 s apart for one subscriber may fail | §9 |
| 5 | UAT | No test environment: UAT runs on production with Zoiko's inventory SIMs; test-plan requests by Zohodesk ticket | §15 |
| 6 | Brand / tenant scope | Zoiko and DriverX are separate brands under separate MSAs, one account and credential each; sub-brands need T-Mobile Third-Party Reseller approval and share the parent's credential | §3 |
| 7 | Doubled batch path | Correct as documented | §6 |
| 8 | eSIM RSP version | Not applicable at API level | §6 |
| 9 | Service codes, IP allowlist | Access in place; `136.114.16.250` whitelisted | §5 |

---

## 1. What this integration is for

Nexus is the **southbound provider that actually does the thing**. When a
ZoikoNex order completes, Nexus is what activates the SIM. When a customer ports
in, Nexus submits it to T-Mobile. When a subscriber is suspended for non-payment,
Nexus is what stops the service.

That makes it materially different from the connectors already registered. Stripe
can fail and an invoice is merely unpaid. Nexus failing means a customer has no
phone service, or has service they are not paying for, or a port that is stuck
between two carriers. Provisioning effects are also frequently **not reversible
by a second call** — a completed port-out cannot be undone by asking politely.

INT-API-009 and INT-API-016 therefore apply with full force: every state-changing
operation needs idempotency, and an ambiguous outcome must be resolved by
querying provider state, never by blind retry.

## 2. Ownership boundary

```
Order Management ──┐
Usage Ingestion  ──┼── CanonicalProvisioningContract ──► Nexus adapter ──► api.nexus.mvnoc.ai
Customer Lifecycle ┘   providercontract/provisioning.go     (adapter/nexus)
```

**INT-ARC-002/009/010.** `MSISDN`, `ICCID`, `SOC`, `TAC` and Nexus result codes
are provider vocabulary and terminate in the adapter. No core domain imports a
Nexus type, and no core domain branches on a Nexus result code. A `SOC` is a
T-Mobile service-ordering code; the canonical model already has products and
features, and the mapping between them is a registered `MappingDefinition`
(INT-ARC-012), not a switch statement.

**Not negotiable:** if replacing Nexus with another MVNE would require changing
`order-management-provisioning`, this IDD has been implemented wrongly.

## 3. Authentication

| Step | Detail |
|---|---|
| Credential | Username + password, issued by MVNOC per **partner account** |
| Login | `POST /auth/login` → `{"username", "password"}` |
| Token | Bearer JWT, **4-hour lifetime** |
| Use | `Authorization: Bearer <token>` on every other call |
| Refresh | Re-login. There is no refresh-token endpoint. |
| Role on token | `nexus_api_partner_system_account` |

### Why `JWT_PASSWORD_GRANT` and not an existing auth type

Neither of the two plausible fits is honest:

- **Not `OAUTH2_CLIENT_CREDENTIALS`** — there is no token endpoint, no
  `grant_type`, no scope. Recording it as OAuth would make the registry describe
  a protocol the adapter does not speak.
- **Not `API_KEY`** — an API key does not expire on a timer. That difference is
  the entire reason a refresher must exist, and flattening it would hide the one
  operational fact that matters.

INT-SEC-002 requires a provider-forced constraint to be **recorded with
compensating controls**, not disguised. Compensating controls here: least-scope
account, source-IP restriction (§5), managed secret storage, rotation, and
monitoring of login failures as a security signal.

### Two partner accounts, one connector

Zoiko Mobile and DriverX Mobile hold **separate MVNOC accounts** producing
independently-scoped tokens. They are two auth contexts, not one shared login.

~~They are nonetheless served by one connector declared `scope_type = PARTNER`.~~
**Superseded by the 2026-10-21 answer below:** each brand is its own tenant with
its own connector, and a connector belongs to one tenant, so each Nexus
connector is `scope_type = TENANT` (the default, INT-ARC-015), with the brand's
credential (INT-TEN-002). The cost is registering and certifying the operations
once per brand connector; `/operations/seed` and `/reference-data/apply` make
that one call each.

Credentials live at
`zoikonex/tenants/{tenant_id}/connectors/{connector_id}/{environment}` — the path
is derived, never supplied by a caller, so one tenant cannot read another's.

✅ **Answered (2026-10-21):** there is no brand dimension below the account. Zoiko
and DriverX are separate brands under separate MSAs, each with one account and
one credential. A sub-brand added under either needs **T-Mobile approval through
a Third-Party Reseller application** and then uses its parent's account and
credential — MVNOC will not issue sub-brand credentials.

So the model is **one connector per parent brand** (each in its own tenant), and
sub-brands provision through their parent's connector. Two consequences:
- a sub-brand must not provision until its reseller approval is recorded —
  **enforced** (0.10.0): `connector_brand_authorizations` holds the approval
  reference and dates, and a write made in a sub-brand's context without an
  active one is refused (`BRAND_NOT_AUTHORIZED`);
- callbacks carry no brand at all, so the sub-brand a callback concerns is
  resolved from the subscriber (§7), never from the payload.

### Token lifecycle — implemented (phase 2)

`internal/adapter/nexus/token.go`. Tokens are cached per
`(tenant, connector, environment)` and renewed 15 minutes before expiry.

Tenant is in the cache key and that is the point of the design: a cache keyed on
connector alone would hand one brand's token to the other brand's provisioning
call — a live action against a subscriber, authenticated as the wrong partner.
Environment is in the key for INT-LCM-010.

| Decision | Reasoning |
|---|---|
| Refresh 15 min early | Covers clock skew, a call already in flight with a token that was valid when it left, and one failed login with time to spare. A token expiring mid-call surfaces as a 401 from a provisioning endpoint — indistinguishable from a credential fault at the worst moment. |
| `exp` claim beats the documented 4 hours | The provider's own answer beats our assumption about it. Four hours is what MVNOC currently does, not a contract. |
| 2-minute floor | Without it, a token shorter than the refresh margin would compute as already expired and re-login on every single call. |
| Signature not verified | We are not making an authorization decision from this token — only deciding when to stop using it. It arrived from the issuer over TLS, and the party that verifies it is Nexus. |
| Single-flight logins | A burst on a cold cache would otherwise perform one login each. Against an endpoint whose rate limit is still unknown (§9), that is how an integration throttles itself in its first busy minute. |
| `Invalidate` on 401 | A token can stop being accepted before it expires — revoked account, provider-side rotation. Without this the cache serves a dead token until its own clock runs out. |
| Login body never in an error | A login response can echo the submitted username (INT-DPR-006). |

⛔ **Still open — the login response shape.** Testing observed `200 Login
Success`; the JSON field carrying the token was never pinned. `extractToken`
therefore accepts `token`, `access_token`, `accessToken`, `jwt`, `id_token`,
`bearer_token` and one level of `data`/`result`/`response` nesting. That breadth
is deliberate and temporary: guessing one name and being wrong would fail as
`ErrNoTokenInResponse` on the first real call. It collapses to a single field once
MVNOC confirms, and the test in that package is where it gets pinned.

A `200` with no token is an error, not a success — consistent with §8.

## 4. Credential status ⛔ COMPROMISED

The working credentials for both accounts were **shared in plaintext over chat**
during testing on 27 Aug 2026.

**INT-LCM-005 gives this a 1-hour absolute window** for revocation and connection
suspension. It is not a backlog item. Both passwords must be rotated by MVNOC and
the new values submitted through `POST /v1/connectors/{id}/credentials` — never
pasted anywhere else — before any further work touches a live account.

Nothing else in this document is blocked by the rotation. Phases 1 through 4 can
proceed against fakes.

## 5. Network

All requests must originate from the whitelisted static IP
**`136.114.16.250`** (the `zoikonex-prod` VM). T-Mobile rejects anything else at
the network edge regardless of a valid token.

**INT-SEC-017:** an inbound source-IP allowlist is defence in depth and never
replaces cryptographic authentication. Here the allowlist runs the other way — it
constrains *our* egress — which makes it an availability dependency rather than a
security control on its own.

✅ MVNOC confirmed `136.114.16.250` is whitelisted (2026-10-21).

⛔ **Still open (ops):** confirm the pods' egress actually presents as
`136.114.16.250`. This is NAT/gateway configuration, not something the
application-level egress guard controls, and it will fail as an opaque
connection reset rather than a clear error if wrong.

## 6. Endpoint surface

13 categories. The source document estimates "~46 operations"; enumerating it
gives **50**, of which `POST /auth/login` is excluded — it is how the connection
authenticates rather than a business operation, and it is handled by
`TokenProvider`, which resolves the credential itself. That left **49
registrable operations**, all catalogued in
`internal/adapter/nexus/catalog.go` (phase 4). MVNOC's swagger of 2026-12-12
(58 operations) adds **8** and removes none: batch deactivate, reactivate and
plan change with their status reads, `POST /device/query_imei` and
`PUT /device/imei_blacklist`. **57 registrable operations** in all.

The two IMEI operations are keyed by a device, not a subscriber, so UAT refuses
them like device lookups (§15, Q7): naming a test SIM in an IMEI-blacklist
request does not make the IMEI a test device. UAT also refuses every
batch-status read (`…/batch/id/{id}`): it names no subscriber and answers per
line for whoever was in the batch. A UAT batch's results arrive by its
`BatchCompleteNotification` callback.

Every one becomes a row in `integration.connector_operations`, individually
certified — an uncertified operation is refused at invocation (see
`TestUncertifiedOperationIsRefused`). The matrix is an allowlist, not
documentation: an operation absent from the catalogue cannot be called at all.

`POST /v1/connectors/{id}/operations/seed` registers the whole catalogue in one
governed action, everything `UNCERTIFIED`. There is no parameter to change that:
certification means a gate was exercised, and a bulk registration exercises
nothing.

### Retryability — one rule, derived not chosen

`is_retryable` is **true only for reads**. Everything else is false, including
operations that look harmless:

| Effect class | Count | Retryable | Why not |
|---|---|---|---|
| `READ` | 21 | **yes** | no side effect |
| `CONFIG` | 6 | no | changes subscriber configuration |
| `MUTATE_REVERSIBLE` | 4 | no | changes service state (incl. IMEI blacklist ADD/REMOVE) |
| `NOTIFY` | 1 | no | a duplicate SMS is visible to the customer |
| `COMMERCIAL` | 6 | no | a duplicate charges twice |
| `MUTATE_IRREVERSIBLE` | 12 | no | no second call undoes it |
| `BATCH_SUBMIT` | 7 | no | blast radius is the batch, not one subscriber |

INT-API-015 permits an automatic retry of a state-changing call only where
idempotency is proven. ✅ MVNOC confirmed (2026-10-21) that Nexus does **not**
deduplicate on `partnerTransactionId`, so this is now settled rather than
provisional: **no state-changing operation is ever retried automatically.**

The effect class is recorded in the catalogue alongside the resulting
`is_retryable`, so a later reader can tell whether a `false` was reasoned about
or merely copied.

### One path is registered as documented, not as it probably should be

`GET /subscriber/subscriber/sim/batch/id/{id}` — "subscriber" doubled, where every
sibling batch-status path has it once. It was registered exactly as documented
and flagged unverified rather than "fixed". ✅ MVNOC confirmed (2026-10-21) the
doubled path is correct; the flag is cleared and a test now guards the path
against being "corrected".

### Certification ordering

**Read-only first.** These have no side effect, so they can be certified against
a real credential without risk to a live subscriber:

| Operation | Path | Use |
|---|---|---|
| Subscriber information | `POST /subscriber/information` | First smoke test |
| Device capability | `POST /device/device_info` | IMEI/TAC lookup |
| SIM provisioning status | `POST /device/sim` | Provisioning, not network, status |
| HLR query | `POST /subscriber/hlr` | Network registration |
| Usage | `POST /subscriber/usage` | Voice/SMS/data + SOC behaviour |
| eSIM profile summary | `POST /esim/profile/summary` | Profile state |
| Port eligibility | `POST /port/eligibility` | Pre-order check |
| Port status | `POST /port/status` | In-flight port |
| Coverage | `POST /network/coverage_information` | Address / lat-long |
| Activation footprint | `GET /network/activation_footprint/zip/{zip}` | ZIP check |
| Result codes | `GET /result_code/all_result_code_examples` | Error taxonomy — see §8 |

**State-changing, certified only after the read-only set passes.** Grouped by how
bad an accidental duplicate is:

| Risk | Operations |
|---|---|
| **Irreversible or customer-visible** | `PUT /port/activate`, `DELETE /port/cancel`, `PUT /port/change_msisdn`, `PUT /subscriber/deactivate`, `PUT /subscriber/msisdn_change`, `PUT /subscriber/sim_change` |
| **Service-affecting, reversible** | `PUT /subscriber/suspend`, `PUT /subscriber/restore`, `PUT /subscriber/reactivate`, `PUT /subscriber/sim` |
| **Commercial effect** | `POST /subscriber/plan_purchase`, `PUT /subscriber/plan_change`, `PUT /subscriber/modify_soc`, `PUT /subscriber/plan_expiration`, `PUT /plan/plan_code/{plan_code}`, `PUT /billing/billing_code` |
| **Feature / config** | `PUT`/`DELETE /subscriber/feature`, `PUT /subscriber/feature/replacement`, `PUT /address/e911`, `PUT /network/voicemail_language`, `POST /network/voicemail_password_reset`, `PUT /network/cancel_device_location` |
| **eSIM lifecycle** | `PUT /esim/download_order`, `PUT /esim/confirm_order`, `PUT /esim/cancel_order`, `POST /esim/qr` |
| **Notification** | `POST /notification/sms` |
| **Batch** | `POST /subscriber/suspend/batch`, `/restore/batch`, `/sim/batch`, `POST /billing/billing_code/batch` + their `GET .../id/{id}` status reads |

### Idempotency

Most endpoints accept an optional `partnerTransactionId`. **It is mandatory in
this integration, not optional**, for every state-changing operation
(INT-API-009). It identifies one request and is never the ZoikoNex idempotency
key, which a replay reuses; the key is recorded beside it on the invocation
ledger, so a retry is still attributable on both sides of the boundary
(corrected 2026-12-17: this sentence said the id carried the key, which
contradicted the implementation note below).

✅ **Answered (2026-10-21):** Nexus does not deduplicate. The same id may be sent
on several requests, and Nexus generates one if none is sent; MVNOC recommends a
unique id per request. Every state-changing operation is therefore
non-retryable, and an ambiguous outcome goes to `OUTCOME_UNKNOWN`, resolved by a
status query.

**Implemented:** the gateway stamps a fresh `partnerTransactionId` on every
request — not the idempotency key, which a replay would reuse — and records it
on the invocation ledger (`provider_transaction_id`, migration 000023). It is
the key a callback is matched back on (§7).

**Write or read is the catalogue's call.** The gateway asks the adapter whether
an operation mutates, from its effect class; an unknown operation name counts as
a write. `is_retryable` on the registered operation is set by an operator and
cannot turn a write into something that is retried or dead-lettered. Format: `ZN` + 20 base32 characters.
⚠ The allowed pattern and maximum length are undocumented; T-Mobile answers
`GENS-0426 Invalid pattern for partner-transaction-id` for a bad one, and every
MVNOC sample is short and alphanumeric. Confirm on the first live call.

### eSIM specification pinning

INT-TEL-007 requires the exact contracted RSP version to be pinned, not
"latest". The eSIM endpoints imply consumer RSP (SGP.22).

✅ **Answered (2026-10-21):** not applicable at the API level. Previously: get the exact SGP.22 version MVNOC implements and record it in
`integration.telecom_gateways.rsp_spec_version`.

### Number portability

INT-TEL-011 makes portability a jurisdiction-scoped interface with a named
legal/compliance owner. This is US-only (T-Mobile US), and the port endpoints
must not be reused for any other jurisdiction without its own IDD.

⛔ **Open:** name the compliance owner for US portability.

## 7. Tenant resolution

**Outbound is trivial and is the whole surface today.** ZoikoNex initiates every
call, so the tenant is already established by the request context — there is no
resolution problem in this direction.

MSISDN and ICCID are **external identifiers**, not ZoikoNex keys (INT-MAP-001).
Each is registered in `integration.external_identifiers`:

| External | Canonical |
|---|---|
| `msisdn` | `Subscriber` |
| `iccid` | `SIM` |
| `imei` | `Device` |

This is what lets a shared credential serve sub-brands safely: the MSISDN → tenant
mapping is owned by ZoikoNex, not inferred from anything Nexus says.

✅ **Answered (2026-10-21): yes.** Nexus pushes callbacks for activation, port-in
(including with change-MSISDN and update), auto-renewal, usage thresholds,
port-out validation and deactivation, device swap, roaming, SMS replies and batch
completion. Payloads and expected replies are in **Appendix A**. So §17.1
applies, and the bullet below marked "If yes" is the design. Points the spec
settles:

- **Tenant resolution.** No callback carries a partner or brand id. Resolution
  order: `partner-transaction-id` → the invocation ledger row that sent it (its
  tenant) → else MSISDN/ICCID via the external-identifier registry → else
  `batchId` for batch notifications. Unresolvable callbacks are quarantined,
  never guessed.
- **Authentication.** The spec shows no signature or auth header. INT-SEC-017
  forbids a source-IP allowlist as the only control, so until MVNOC supports an
  auth header the receiver uses an unguessable per-connector URL token *and*
  MVNOC's source IPs. ⛔ MVNOC's source IPs have not been provided.
- **Port-out validation is synchronous and inbound.** When another carrier asks
  for one of our numbers, Nexus asks *us* to validate the account number and PIN
  and expects a result code (`7A` MDN_OK, `8A`, `8C`, …) in the reply. That check
  belongs to customer-account, which must expose it.
- **Reply shape.** Every other notification expects
  `{"Timestamp":"YYYYMMDDHHmmZ","message":"success"}`.
- **Key hygiene.** The spec's own samples carry stray spaces in keys and values
  (`" batchId"`, `"requestType": " BatchCompleteNotification"`); the parser trims
  both.

✅ **Built (0.11.0, migration 000025).** `POST /v1/callbacks/nexus/{endpoint_id}/{token}`:
per-connector endpoint (one connector per parent brand, DEC-004, so the
endpoint establishes the tenant), URL secret stored as a hash, source allowlist
as data, redeliveries recognised by body digest (always, for a notification
answering our request; within the endpoint's window otherwise), stored before
acknowledgement, the `partner-transaction-id` completes the invocation that
sent it — a hold awaiting resolution is non-final, and a notification that
beats its invocation is applied when the invocation is written — and every
notification published as `integration.nexus.<type>.received.v1`. Only an
allowlist of each type's fields is stored or published (0.11.1). Tenant
resolution by transaction id or MSISDN is therefore not needed for routing;
it remains available for consumers.

⛔ **Still open:** MVNOC's source IPs (until supplied the allowlist is empty and
every callback is refused); whether MVNOC can send an auth header instead of a
URL secret; whether and how MVNOC retries a callback we answer non-200; the
`status` value for a port-out answer other than `7A`; the timezone of batch
`completionDateTime`. The port-out validator is built in customer-account
(0.23.0, D08 #196); a number ZoikoNex does not hold is answered `6H` and queued
for an agent.

- **If yes:** an inbound endpoint is registered and tenant resolution goes through
  the routing-key resolver. INT-TEN-003 then requires a *trusted routing
  attribute*, and if Nexus offers none, the resolver must key on the MSISDN via
  the identifier registry — which is acceptable because ZoikoNex owns that
  mapping, but it must be a registered resolver rather than a payload claim.
- **If no:** provisioning state must be **polled**, which is a materially
  different design: it needs a scheduler, a backoff policy, and an explicit
  answer to how long a port can sit in-flight before it becomes an incident.

## 8. Errors and result codes

Nexus returns structured business result codes — e.g. `105 — subscriber is not
valid` — with HTTP 200. **A 200 is not success.** The adapter classifies on the
result code, not the status code, and this is the single most likely place for a
wrong implementation to look correct.

`GET /result_code/all_result_code_examples` returns the full taxonomy and is the
input to that classification. Each code must be mapped to exactly one of:

| Class | Retry? | Meaning |
|---|---|---|
| `SUCCESS` | — | Effect applied |
| `BUSINESS_REJECTION` | **No** (INT-API-017) | Deterministic; retrying repeats the same answer |
| `TRANSIENT` | Yes, bounded backoff + jitter | Provider-side temporary |
| `RATE_LIMITED` | Yes, honouring any advertised delay | Quota |
| `AUTH_FAILURE` | **No** | Token invalid → re-login once, then fail |
| `OUTCOME_UNKNOWN` | **No** (INT-API-016) | Query provider state before deciding |

### Classification — implemented (phase 3)

*Superseded in 0.12.0:* `resultcode.go` and its one-code table were removed; classification is the per-connector registry below (`internal/domain/resultcode`, `adapter/nexus/interpreter.go`). Classification is on the **result code**;
the HTTP status is consulted only for outcomes that never reached business logic
(401/403, 404, 429, 5xx).

**The verified table currently holds one code.** `105 — subscriber is not valid`
is the only code this integration has observed with its own eyes, and the table
holds nothing that has not been verified. An unrecognised code does **not**
default: it is `UNMAPPED_PROVIDER_ERROR` on a read and `OUTCOME_UNKNOWN` on a
write, both non-retryable and both loud.

**The one assumption made anywhere in this integration:** a 2xx carrying no
result code at all is treated as success. Many APIs include a code only on
failure, and the observed 105 response is consistent with that. It was chosen
over the alternative — inventing a set of success codes — because that would have
been a guess wearing the costume of a specification. It is one line to change
once the taxonomy arrives.

**Reads and writes classify differently, deliberately:**

| Situation | Read | Write |
|---|---|---|
| Unrecognised result code | `UNMAPPED_PROVIDER_ERROR` | `OUTCOME_UNKNOWN` |
| HTTP 5xx | `PROVIDER_UNAVAILABLE`, retryable | `OUTCOME_UNKNOWN`, **not** retryable |
| Undecodable body | `UNMAPPED_PROVIDER_ERROR` | `OUTCOME_UNKNOWN` |

A 5xx on a write means the request was transmitted and may have been applied
before the provider failed to answer. Reporting it as merely "unavailable"
invites a retry, and a retried activation allocates a second number. INT-API-016
requires provider state to be queried instead, and `OUTCOME_UNKNOWN` is
non-retryable precisely so nothing does it automatically.

### Registry — implemented (migration 000023)

The verified table is no longer code. What each code means is a row in
`integration.provider_result_codes`, imported per connector from the provider's
own documents (`POST /v1/connectors/{id}/result-codes/import`). The Nexus
reference document is `services/integration-ecosystem/reference-data/nexus/result-codes.json`:
Nexus's own codes (`GET /result_code/all_result_code_examples`, 2026-12-16), all 322
T-Mobile GENS codes, and the port reason codes. Code
decides how a class is treated; the registry decides which class a code is.

- **In a direct answer, success is `00` and `100` is "Change MSISDN Failed"**
  (Nexus's own list). The adapter tells it from a callback's `100` by where the
  code sits in the answer.
- **"... Failed" codes give no reason**, so on a write they are
  `OUTCOME_UNKNOWN`: look up the line before trying again.
- **In a callback, `100` is success; `100` with status `INPROGRESS` is `PENDING`** (async spec).
  A pending answer is accepted, not applied, and must not be billed against.
- **One code, several meanings.** `GENS-0322` is an error ("Product cannot be
  added…") and a warning ("SLO is auto added for …"); `GENS-0403` is a timeout
  and a quota refusal. A row's optional `message_match` selects by message.
- **Port reasons** (`8A-…`, `6P-…`, `MPE…`) arrive in `GENS-0047`'s message and
  are stored as message-specific rows of that code, each with its remedy.
- **T-Mobile's "Retriable: Yes" means "correct and resubmit".** It is kept
  verbatim as `provider_resubmittable` and never drives automatic retry.
- **Warnings ride on success.** A response may carry several results; the most
  severe decides, so a warning never masks a refusal.

**The live gateway now uses it.** Until 2026-10-21 the outbound gateway recorded
any HTTP 2xx as `SUCCESS` and the classifier above was not wired in at all, so a
refused activation was logged as a successful one. The gateway now interprets
every Nexus answer against the connector's registry and records
`PROVIDER_REJECTED`, `PENDING` or `OUTCOME_UNKNOWN` with the provider's code,
remedy and warnings. `TestNexusOnboardingFlow` guards it.

✅ Nexus's own codes were imported on 2026-12-16. `154` and `159` carry no
meaning in Nexus's list and stay `UNMAPPED`, like any unknown code:
`OUTCOME_UNKNOWN` on a write, which is loud and safe.

✅ Closed in 0.12.0. The adapter's canonical-contract path no longer classifies:
the provider gateway passes it the invocation gateway's registry classification (`ParseInterpreted`), the legacy `Parse` refuses every answer, and the hard-coded table is deleted.
Subscriber state is resolved only through registered STATUS mappings (UNKNOWN otherwise).

## 9. Rate limits, timeouts, bulkheads

✅ **MVNOC's limits (2026-10-21):**
- bulk requests: **at most 4 TPS**;
- provisioning (activation, deactivation, plan change, …) for one subscriber:
  **at most 20 per hour**;
- provisioning calls for one subscriber **3–5 seconds apart** may fail.

✅ **Enforced (0.10.0).** As data: `connector_rate_policies`, scoped per
connector or per subscriber, matched on the catalogue's effect class or
`ANY_WRITE`. Enforced before dispatch and across replicas: each call reserves a
slot in `rate_policy_usage` under a transaction-scoped advisory lock on the
bucket, all of a call's policies or none, and a refusal answers `429` with the
real `Retry-After`. MVNOC's values are `reference-data/nexus/rate-policies.json`;
"3–5 s" is applied as 5 s and "bulk" as the catalogue's `BATCH_SUBMIT`
operations — both recorded in the data. The remaining values below are still
placeholders.

| Control | Placeholder | Standard |
|---|---|---|
| Requests/minute | unknown | INT-API-018 — enforced client-side before dispatch |
| Concurrency | 10 in-flight per connector, 50 per tenant, per replica — **enforced (0.17.0)** | INT-API-019 — partner bulkhead |
| Timeout | 30000 ms. The registry default of 5000 ms is too short: on 2026-12-16 `/subscriber/hlr` did not answer within it twice and a plan change took 4.3 s. Set on the connector with `PATCH /v1/connectors/{id}/timeout` | INT-API-014 |
| Retry | 3 attempts, exponential + jitter, retryable classes only | INT-API-014/015 |
| Circuit breaker | ≥50% failure over 20 attempts, ≥10 observations; one probe after 60 s, doubling to 15 min — **enforced (0.17.0)** | INT-REL-001, ED-2026-08 §8.2 |

✅ **Breaker and bulkhead (0.17.0).** Every provider attempt passes the
connector's breaker and bulkhead before dispatch (the ED-2026-08 §8.2
implementation already used for webhook delivery). Failure means the provider
is unhealthy — transport errors, timeouts, 5xx, 408/425/429, or an interpreted
answer classed `TRANSIENT`, `PROVIDER_FAULT` or `RATE_LIMITED` (GENS-0403).
A business refusal, any other 4xx, or the caller cancelling never counts: one
bad request must not suspend a partner for every tenant. A refused call is
`REJECTED` with nothing sent (`503 PROVIDER_SUSPENDED`, idempotency key freed),
and a retry is not sent once the breaker opens mid-sequence. Breaker OPEN is a
P1 connector alert, a full bulkhead P3 (RUNBOOK §8.6). State is per replica:
with N replicas concurrency is N × the limit and each replica trips on its own
view. MVNOC's contractual limits remain the cross-replica rate policies above;
the 10 in-flight figure is still ours, not MVNOC's, and should be confirmed.

A provider quota discovered by being throttled is a quota discovered too late, so
these need confirming rather than tuning empirically against production.

## 10. Data protection

| Field | Classification | Handling |
|---|---|---|
| MSISDN, ICCID, IMEI | RESTRICTED (personal data) | Redacted from debug logs (INT-DPR-006) |
| E911 address | RESTRICTED | Purpose-limited to emergency provisioning |
| Activation codes, matching IDs, confirmation codes | **HIGHLY_RESTRICTED** | INT-TEL-009 — never in ordinary logs or analytics |
| Nexus password | HIGHLY_RESTRICTED | Vault only; never in an event, log or ticket |
| Bearer token | HIGHLY_RESTRICTED | In-memory only; never persisted |

Residency: US (T-Mobile US). INT-DPR-005 — a connection constrained to a
jurisdiction cannot silently fail over elsewhere.

## 11. Reconciliation

Nexus creates **provisioning** effect rather than direct ledger effect, so this
is not a three-way ledger match. What must reconcile is subscriber state:

| Check | Why |
|---|---|
| ZoikoNex subscriber state vs Nexus HLR/subscriber state | A subscriber active in Nexus but not in ZoikoNex is unbilled service — revenue leakage |
| ZoikoNex SIM inventory vs Nexus eSIM profile state | INT-TEL-008 |
| Usage reported by Nexus vs usage ingested | Completeness (INT-REC-002) |
| In-flight ports older than the agreed SLA | INT-TEL-006 — timeliness breach is an incident, not silent acceptance |

The engine exists (0.7.0, migration 000021) and the platform leg needs no
second leg to find the breaks that matter most here, each a P1:

- an invocation that ended `TIMEOUT` or `OUTCOME_UNKNOWN` with no final callback
  since. Nexus records an uncertain write as `OUTCOME_UNKNOWN`, never `TIMEOUT`;
  before 0.13.0 only `TIMEOUT` was checked, so none of Nexus's were reported;
- an idempotency claim still `IN_FLIGHT` an hour after it was taken: the process
  stopped between dispatch and recording (or settling the claim failed), so the
  call may have reached Nexus with no ledger row. The claim is reported, never
  released — releasing it would let a retry send the write again.

- a write Nexus accepted for later completion (`100 INPROGRESS`, recorded
  `PENDING`) with no final callback within its operation's **completion
  deadline** (0.19.0, migration 000029). A hold (a port awaiting resolution) is
  not final and still counts. Until 0.19.0 nothing reported these, and with
  MVNOC's callback IPs not yet allowlisted every async write would have stayed
  `PENDING` silently.

Each run judges the window one grace period (1 h) behind its own, so every row
is judged once, by the first run in which it is old enough. Overdue `PENDING`
writes use the same rule with the operation's own deadline in place of the
grace period: a row is judged by the run whose period contains
`created_at + deadline`.

The deadline is **data per operation** (`connector_operations.completion_deadline_seconds`,
`PUT /v1/operations/{id}/completion-deadline`), not a default: an activation
completes in seconds and a port in days, so one number would either page on
every port or hide every lost activation. It must be MVNOC's stated completion
time per operation (open item 23). An operation without one is not reported;
the readiness report lists every registered write that has none under G6.

The subscriber-state, eSIM and usage checks in the table above need a provider
leg that reads Nexus state, and the port-SLA check needs the agreed SLA.

## 12. Certification gates (INT-LCM-004)

| Gate | Status | Blocker |
|---|---|---|
| G1 Contract | ◐ | All 57 operations catalogued (2026-12-12 swagger); doubled path confirmed; result codes are a per-connector registry with the GENS table as reference data (§8). Nexus's own codes imported 2026-12-16. Two answers captured and passing (2026-12-16); the failure, device and write fixtures cannot be captured during UAT on production |
| G2 Security | ◐ | Credentials reported rotated 31 Aug (unverified from here — the readiness report reads recorded credential state rather than asserting either way). Egress IP confirmed whitelisted by MVNOC 2026-12-15 (§5) |
| G3 Tenancy | ◐ | Outbound resolution ready; callback receiver built (0.11.0) and sub-brand reseller approval recorded and enforced (0.10.0). Blocked on MVNOC's callback source IPs — until allowlisted every callback is refused, now recorded and alerted P1 (0.20.0) — and the port-out validator is built (item 15, 0.23.0). *(This row read "receiver not built, approval not enforced" until 0.20.0, though both shipped in 0.10–0.11.)* |
| G4 Canonical | ◐ | Contract, ACL and mapping registry all implemented. Needs the actual T-Mobile plan codes and SOCs entered and attested by a second identity — the registry refuses to resolve through an unregistered mapping, so an activation still cannot resolve a plan until they are. Registered 2026-12-16 for both brands by super-admin override (000035, reason stored): PLAN, BILLING_CODE and STATUS (ACTIVE, SUSPEND, DEACTIVATED as Nexus returned them). A canonical subscriber read of each test line answers ACTIVE |
| G5 Reliability | ◐ | The live gateway classifies every Nexus answer against the registry; writes are non-retryable (confirmed: no deduplication) and uncertain writes are `OUTCOME_UNKNOWN`. MVNOC's limits (§9) are not yet enforced |
| G6 Reconciliation | ◐ | All three legs implemented; unresolved writes and unsettled claims surface as P1 exceptions (§11). finance-fabric-ledger now exposes `GET /v1/reconciliation/journal-entries`, and the ledger pairing matches on `correlation_id` since the ledger has never seen an idempotency key. Full coverage requires `LEDGER_URL` and `LEDGER_SERVICE_TOKEN` in the deployment; without them the leg reports unavailable and a run records INCOMPLETE_COVERAGE. `PENDING` writes past their operation's completion deadline are P1 (0.19.0); the deadlines themselves await MVNOC's completion times (item 23) |
| G7 Operations | ◐ | Runbook §8 written; independent disablement available (kill switch, per-operation revocation); readiness computed from code; UAT-on-production guard enforced (0.10.0). Connector alerts against MVNOC's limits evaluated every 5 min (RUNBOOK §8.6, 0.13.0); incidents and reconciliation exceptions listed over the API, exceptions worked to resolution. incidents worked to resolution (0.14.0) and published as `integration.incident.*.v1` events (0.15.0). No on-call consumer subscribes yet |
| G8 Resilience | ◐ | A write interrupted by a process stop is never re-sent and is reported as a P1 (§11). Provider calls pass a per-connector circuit breaker and bulkhead (0.17.0, §9) — until 0.17.0 the readiness report listed these as done although only webhook delivery had them. A caller leaving mid-call (client disconnect, deploy cutting the drain short) no longer turns a write Nexus already has into OUTCOME_UNKNOWN or loses its ledger row (0.18.0). Dependency-failure and restart behaviour still to be exercised against the provider |

**Cross-cutting pack (X01–X09):** what ZoikoNex's own side of each X test is
evidenced by, and what each still needs from MVNOC or ops, is in
[Appendix B](ZN-INT-IDD-001-appendix-b-x-pack.md). It is code-level evidence,
not the §7 test records ZN-INT-MVNO-001 requires for certification. The §7 records for the operations certified on 2026-12-16 are in
[Appendix C](ZN-INT-IDD-001-appendix-c-uat-records.md); they still need a reviewer.

**No gate can pass today.** The connector may be registered and may enter
SANDBOX; it cannot become ACTIVE (migration 000018 enforces this — ACTIVE is
reachable only from CERTIFIED).

This table is now also computed, not just written down:

```
GET /v1/connectors/{id}/certification-readiness
```

`internal/adapter/nexus/readiness.go` derives each gate's status from the state of
the code and reports what blocks it. It exists because a hand-maintained gate
table drifts optimistically, and because "is Nexus ready?" should be answerable
without asking anyone who might remember it being ready once.

Nothing in that report can mark a gate PASSED — the strongest value is
`READY_TO_ASSESS`. Passing a gate means exercising it against the provider and
recording evidence against the connection.

### G1 contract corpus — two real answers

`internal/adapter/nexus/testdata/` holds two answers Nexus sent on 2026-12-16,
identifiers replaced: the full result-code list and a successful subscriber read.
Both pass `contract_test.go`. The list has two template rows with no meaning
(154 "fieldName", 159 "detail"); the test skips exactly those.

The other seven manifest entries skip with their reason. The unknown-subscriber
failure and both device reads are refused before Nexus while the connector is in
UAT; the write fixtures would change a live line. They are captured after go-live
or not at all. The duplicate-write question is already answered (Nexus does not
deduplicate, see Idempotency).

**Envelope, from MVNOC's swagger (Nexus API v1, received 2026-12-12).** Every
synchronous answer is `{"resultCode": {"code", "message", "description",
"partnerTransactionId"}, "result": {…}}`: the code is an object and the data is
under `result`. The adapter and the interpreter read this shape; earlier
readings (`resultCode` as a string, a `data` wrapper) are still accepted. Device
capabilities appear only as undocumented name/value pairs under
`result.deviceInfo[].deviceGroup[].specification`, so they stay `UNKNOWN`. The captured subscriber read confirms this shape.

That directory's README lists what is still missing and the rules for adding a
fixture. The corpus manifest in the test file enforces that a captured fixture is
actually exercised and that each operation has both a success and a failure case.

## 13. Open items, consolidated

**Blocking (ops):**
1. Rotate both passwords — 1-hour window, INT-LCM-005. ⛔
2. Confirm pod egress presents as `136.114.16.250` (MVNOC has whitelisted it). ⛔
3. ~~Test MSISDN + ICCID from MVNOC~~ — MVNOC provides no UAT environment; UAT
   uses Zoiko's own inventory SIMs on production (§15). Register them. ⛔
4. Confirm Zoiko Mobile and DriverX Mobile tenants exist in `identity-tenancy`. ⛔

**Answered by MVNOC (2026-10-21):**
5. ✅ `partnerTransactionId` traces only — writes stay non-retryable (§6).
6. ✅ Callbacks exist — receiver still to build (§7, Appendix A).
7. ✅ No brand dimension; one account per parent brand (§3).
8. ✅ SGP.22: not applicable at API level.
9. ✅ Limits documented — still to enforce (§9).
12. ✅ Doubled batch path is correct (§6).

**New, from the answers:**
13. MVNOC's callback source IPs, for the allowlist. ⛔ *(ask MVNOC)* Since
    0.20.0 a callback with the right secret from an unlisted address is
    recorded and raises a P1, and its address is listed at
    `GET /v1/connectors/{id}/callback-refusals` — evidence to put to MVNOC,
    never an allowlist to copy (a leaked secret looks the same).
14. Whether MVNOC can send an auth header on callbacks. ⛔ *(ask MVNOC)*
15. ✅ Nexus callback receiver (0.11.0). ✅ Port-out validator in customer-account (0.23.0): per-line transfer PIN (hash only) and port-out lock; unknown numbers and lines without a PIN are held (`6H`) for an agent. SIM changes are checked against the line's SIM-change lock before dispatch.
16. ✅ Enforce the §9 limits and the §15 UAT guard (0.10.0). Register Zoiko's UAT SIMs and apply the rate-policy file per connector. ◐ (data)
17. ✅ Record and enforce T-Mobile reseller approval for sub-brands (0.10.0). Record each approval as it is granted. ◐ (data)
18. ✅ Confirm the `partnerTransactionId` pattern and length on the first live call (§6).
    Confirmed 2026-12-16: `ZN` + 20 base32 characters (`A`–`Z`, `2`–`7`),
    22 plain alphanumeric characters, fresh per request. Nexus accepted and
    echoed the format across 32 certified UAT calls on 15–16 December 2026;
    [Appendix C](ZN-INT-IDD-001-appendix-c-uat-records.md) lists the latest call
    per operation and every id it shows matches `^ZN[A-Z2-7]{20}$`. The format is
    pinned by `adapter/nexus/interpreter_test.go`
    `TestPrepareBodyStampsUniqueTransactionIDs`.
19. MVNOC's callback redelivery behaviour (retry on non-200? how often, for how
    long, ordering) — sets the default `redelivery_window_seconds` (900 s until
    answered). ⛔ *(ask MVNOC)*
20. Whether a port held with `status: ResolutionRequired` (incl. the `1x`/`6x`
    delay reasons) is later completed under the **same**
    `partner-transaction-id`, and whether delays carry that status. The receiver
    assumes yes: a hold is a non-final refusal the next notification replaces.
    ⛔ *(ask MVNOC)*
21. The `status` value expected in a port-out validation answer for codes other
    than `7A` (`FAILURE` is sent until confirmed). ⛔ *(ask MVNOC)*
22. What an HTTP 4xx **with no result code** means on a read (e.g. a bare 404 from
    `/subscriber/information`): subscriber not found, or endpoint not found?
    `resultcode.Interpret` files it as `BUSINESS_REJECTION` (shared rule, ledger
    `PROVIDER_REJECTED`), but nothing in the provider contract supports either
    `DECLINED` or `RESOURCE_NOT_FOUND`. Until answered, canonical reads report it
    as `UNMAPPED_PROVIDER_ERROR` (fail safe, non-retryable). The write-side
    meaning is undecided and must be settled before any write is exposed.
    ⛔ *(ask MVNOC)*

23. MVNOC's expected completion time per asynchronous operation (activation,
    plan change, SIM change, port-in, …): each becomes that operation's
    completion deadline (§11). Until set, a write whose callback never arrives
    is not reported. ⛔ *(ask MVNOC)*

**Blocking (internal):**
10. ✅ Result-code taxonomy → registry (§8). Nexus's own codes
    imported 2026-12-16.
11. Named compliance owner for US portability. ⛔

## 15. UAT on production

✅ **MVNOC (2026-10-21):** there is no dedicated test environment. UAT happens on
production, using SIMs from Zoiko's own inventory; requests for new test plans go
to MVNOC as Zohodesk tickets.

That inverts the usual safety argument: a "test" activation is a real one on the
T-Mobile network. So before a connector is ACTIVE, state-changing calls must be
confined to **registered test subscribers** — a list held as data per connector,
not in code — and every UAT call recorded as such.

✅ **Implemented (0.10.0):**
- `connectors.uat_mode = PRODUCTION_TEST_SUBSCRIBERS` declares a provider with
  no sandbox. A `SANDBOX` activation request for such a connector qualifies with
  the production credential and needs at least one registered test subscriber;
  once activated it moves the connector to `SANDBOX` — never `ACTIVE`, which it
  used to do.
- A `SANDBOX` connector in that mode can be invoked: every MSISDN/ICCID the call
  names (anywhere in the body, including `newIccid` and batch lists) must be in
  `connector_test_subscribers`; a write naming none is refused; certification is
  not yet required (`REVOKED` still is refused).
- Test subscribers are stored as an HMAC under `SUBSCRIBER_HASH_KEY` with the
  last four digits; the number itself is never stored, logged or evented.
- Every UAT call is `is_uat` on the invocation ledger, so a test activation is
  never billed or reconciled as a customer's.

## 14. Revision history

| Version | Date | Change |
|---|---|---|
| 0.1.0 | 2026-09-01 | Initial DRAFT. Registry fit landed (migration 000019: `MVNE_PLATFORM`, `JWT_PASSWORD_GRANT`, per-tenant credentials). Adapter not built; no gate passed. |
| 0.2.0 | 2026-09-01 | Phase 2: token lifecycle implemented and tested (33 cases). Per-tenant token cache, single-flight login, exp-claim-aware expiry, failure classification. Login response shape still unpinned. No gate passed. |
| 0.3.0 | 2026-09-01 | Phase 3: canonical provisioning contract, ACL and result-code classification (59 cases in the adapter package). `OUTCOME_UNKNOWN` added to the canonical error set. G4 and G5 move to partial; G1 still blocks on the taxonomy. |
| 0.4.0 | 2026-09-01 | Phase 4: all 49 operations catalogued and bulk-registrable, retryability derived from effect class, reads ordered first for certification. Corrects the operation count from the estimated ~46. One path flagged unverified. G1 moves to partial. |
| 0.5.0 | 2026-09-01 | Phase 5/7: contract-test harness and corpus manifest (corpus deliberately empty and skipping, not passing); certification readiness computed from code and served; runbook §8. G7 moves to partial. Certification itself remains blocked on the four ops items in §13. |
| 0.6.0 | 2026-09-01 | Mapping registry implemented (migration 000020): versioned MappingDefinitions with entries, second-identity registration, bidirectional uniqueness, deactivation rather than deletion. Closes the code half of G4; what remains there is data — the plan codes themselves. |
| 0.7.0 | 2026-09-01 | Reconciliation engine implemented (migration 000021): two legs, coverage recorded so a partial comparison cannot be reported as a match, exceptions with materiality and aging. G6 moves to partial. Readiness stops asserting credential state and reads it instead, after the rotation made the hardcoded claim wrong. |
| 0.8.0 | 2026-09-01 | Third reconciliation leg: finance-fabric-ledger exposes a windowed read and integration-ecosystem consumes it over HTTP. Per-pairing join keys, since the three legs share none. G6's remaining blocker becomes deployment configuration rather than missing code. |
| 0.11.0 | 2026-10-21 | Phase 3 (migration 000025): Nexus callback receiver for all 13 notification types; per-connector endpoints with URL secret and source allowlist; callbacks complete their invocations; port-out validation answered synchronously and never approved without a validator. |
| 0.11.1 | 2026-10-21 | Phase 3 review: callback secret redacted from logs; a callback arriving before its invocation is applied when the invocation is written (or on redelivery); a port held for resolution is non-final and replaced by the next notification, a late one recorded `SUPERSEDED`; redelivery is "forever" only for notifications answering our requests and windowed (per endpoint) otherwise; every port-out validation recorded, and an approval that cannot be recorded not given; stored and evented payloads are a per-type allowlist (no SMS text, no port-out account details); explicit rotation; baseline columns and `ON DELETE RESTRICT`. Open items 19–21. |
| 0.10.0 | 2026-10-21 | Phase 2 (migration 000024): UAT on production confined to registered test subscribers and flagged on the ledger; MVNOC's rate limits enforced as data across replicas; sub-brand carrier authorizations recorded and enforced; a SANDBOX activation opens UAT instead of going live; approvals made independent and final; qualification needs evidence and a recorder other than the maker; one open activation request per environment. |
| 0.12.0 | 2026-11-30 | Canonical provisioning READS exposed through the provider gateway: `POST /v1/providers/provisioning/subscribers/lookup` and `…/devices/lookup` (no migration). Nexus adapter registered with a per-connector mapping factory (bound per call, tenant-filtered). The §8 warning is closed: the hard-coded one-code classifier is deleted and the adapter reads the invocation gateway's registry classification. Subscriber state comes only from registered STATUS mappings — UNKNOWN until they are recorded and attested (G4 data item). SANDBOX resolved for reads only in `PRODUCTION_TEST_SUBSCRIBERS` UAT; device lookups refused in UAT (IMEI/TAC not allowlist-verifiable). Identifiers masked to last four in responses. No provisioning write exposed. Device lookups also refused in UAT on the raw `/invoke` path (invocation layer, before dispatch). A bare HTTP 4xx with no result code on a canonical read is `UNMAPPED_PROVIDER_ERROR`, not `DECLINED` (open item 22). |
| 0.23.0 | 2026-12-18 | Line protection (D08, backend #196). customer-account migration 000006: per-line protection (transfer PIN as bcrypt hash, port-out lock, SIM-change lock) and a record of every protected request. Port-out validation: unknown number, no PIN, or 5 refused checks in 24 h answer `6H` and open an agent request; lock `6P`; wrong account, PIN, ZIP `8A`/`8C`/`8D`; all match `7A`. SIM change: `nexus_subscriber_sim_change` (by name or path) is sent only after customer-account answers `ALLOWED` for the body's `msisdn`; a lock, an unregistered line or no answer refuses it before dispatch. Config: `CUSTOMER_ACCOUNT_URL`, `IDENTITY_TOKEN_URL`, `LINE_PROTECTION_CLIENT_ID/SECRET`. |
| 0.22.1 | 2026-12-17 | Corrections, no migration. §6 said `partnerTransactionId` carried the ZoikoNex idempotency key; it never should, and the adapter no longer puts the key in the body: every request gets a fresh id and the key stays on the ledger beside it. Open item 18 closed: the id is `ZN` + 20 base32 characters (22, plain alphanumeric), accepted and echoed by Nexus across the certified UAT calls of 15–16 December 2026 (Appendix C, introduced in 0.22.0 and unchanged). Appendix B X02 row cites the current tests. Provider call bounds enforced in code: `CONNECTOR_MAX_ATTEMPTS` at most 3, 2 min per attempt, 60 s Nexus login, so a write ends within about 6 min and a read within about 9, inside the 15-minute stale-claim threshold; the service drains in-flight writes for up to 6 min 30 s on stop, with production `stop_grace_period` 7 min (§9, G8) |
| 0.22.0 | 2026-12-16 | G1: first fixtures captured from Nexus (result-code list, subscriber read), both passing, and counted by the deployed readiness report. G4 state recorded: mappings entered but unregistered, no STATUS mapping. Timeout 30000 ms (§9) |
| 0.21.0 | 2026-12-12 | Scope corrected: one TENANT-scoped connector per brand tenant (the PARTNER paragraph predated the 2026-10-21 answer). MVNOC's Nexus API v1 swagger (2026-12-12) folded in, no migration. Answers are read in its envelope (`resultCode` object, data under `result`); before, a refusal on HTTP 200 read as success (#121, #122). 8 new operations catalogued (57); IMEI query, IMEI blacklist and all batch-status reads refused in UAT. |
| 0.20.0 | 2026-12-06 | G3/G7 (#79), migration 000030. A callback with the endpoint's correct secret from an address not on its allowlist was only logged — until MVNOC's IPs are known that is every callback, so every result was dropped with no alert. Now counted per endpoint and source in `provider_callback_refusals` (no body stored; a wrong secret is still only logged, so outsiders cannot fill the table), raised as a P1 connector alert naming the addresses, listed at `GET /v1/connectors/{id}/callback-refusals`, and reported as a G3 blocker. The addresses are evidence for MVNOC (item 13), never copied into the allowlist. |
| 0.19.0 | 2026-12-06 | G6 (#79), migration 000029. Reconciliation reported `TIMEOUT` and `OUTCOME_UNKNOWN` writes but never a `PENDING` one, so a write Nexus accepted ("100 INPROGRESS") whose callback never arrived — or was refused at the allowlist — stayed `PENDING` with nobody told. Each operation now carries an optional `completion_deadline_seconds` (`PUT /v1/operations/{id}/completion-deadline`, evented); a `PENDING` invocation not finally completed by then is a P1 `UNRESOLVED_OUTCOME`, holds included. No default: an operation without MVNOC's stated time is not reported, and readiness G6 lists every registered write without one. Open item 23. Partial index on open `PENDING` invocations. |
| 0.18.0 | 2026-12-05 | G8 restart / disconnect (#79), behaviour fix, no migration. Each attempt ran on the caller's request context, so a client disconnecting — or a deploy's drain ending — while Nexus processed an activation cancelled it (a likely success recorded OUTCOME_UNKNOWN), and the ledger row and callback matching then ran on the cancelled context, which Postgres refuses: the activation existed at T-Mobile with no ledger row while the idempotency claim pointed at it. A write is now detached from the caller once dispatched (still bounded by the connector timeout); a caller gone before dispatch still sends nothing; ledger rows and callback matching never use the caller's cancellation. Found: production compose sets no `stop_grace_period`, so Docker kills after 10 s against a 15 s application drain (ops). |
| 0.17.0 | 2026-12-05 | G8 (#79): circuit breaker and concurrency bulkhead on provider calls (§9), reusing the ED-2026-08 §8.2 registry. Health is the provider's, not the request's. Suspended calls are REJECTED with nothing sent, 503 PROVIDER_SUSPENDED / canonical PROVIDER_UNAVAILABLE, key freed; retries stop once it opens. New P1 alert "Provider failing" (until now a provider outage raised none) and P3 "concurrency limit". Readiness G8 had listed the breaker as done when no provider call used one; it now reports it only when the deployment wires it. Config `CONNECTOR_PER_CONNECTOR_CONCURRENCY` (10), `CONNECTOR_PER_TENANT_CONCURRENCY` (50). No migration. |
| 0.16.0 | 2026-12-05 | Appendix B: X01–X09 mapped to evidence for Nexus (#79). New CI-run tests (no migration, no behaviour change): callback forgery, tenant binding, redelivery, out-of-order and store-before-ack in the receiver against an in-memory repository; domain rules for authentication, dedup and the port-out fallback, which had no unit tests; gateway transport failures on writes (timeout after submit and bare 5xx → OUTCOME_UNKNOWN, refused connection → TRANSPORT_ERROR, none re-sent); stale credential refused before dispatch and matching the G7 alert pattern; per-key claim stops a retry after OUTCOME_UNKNOWN reaching Nexus. Each new test was checked to fail when the rule it pins is removed. |
| 0.15.0 | 2026-12-05 | Incidents publish `integration.incident.opened.v1` and `integration.incident.status_changed.v1` through the outbox, in the transaction that writes the incident: on-call routing becomes a subscriber, not a change here. Database tests for every query added in 0.13.0–0.15.0 (they run once `INTEGRATION_TEST_DSN` is provided). |
| 0.14.0 | 2026-12-04 | Migration 000028: incidents get owner, resolution and update attribution; `PATCH /v1/incidents/{id}` (INVESTIGATING, RESOLVED with note, CLOSED). Reconciliation escalations raise one open incident per condition instead of one per run. Readiness G6 reads whether the ledger leg is configured (`LEDGER_URL`/`LEDGER_SERVICE_TOKEN`) instead of claiming the ledger read is missing. |
| 0.13.0 | 2026-12-04 | G6–G8 (#79, no migration). Reconciliation reports Nexus's `OUTCOME_UNKNOWN` writes (it checked only `TIMEOUT`, which Nexus never records for a write) and idempotency claims left `IN_FLIGHT` by a stopped process; the unresolved window moves one grace period back so no row falls between two runs. Connector alerts (RUNBOOK §8.6): credential failure and provider throttling P1, our own rate policies refusing and unmapped result codes P3, one open incident per connector and signal across replicas. Readiness IDD version brought in step (it read 0.11.1). `GET /v1/incidents`, `GET /v1/reconciliation/exceptions`, `PATCH /v1/reconciliation/exceptions/{id}` (INVESTIGATING, RESOLVED with note; no write-off). |
| 0.9.0 | 2026-10-21 | MVNOC's written answers, GENS table and async spec v1.6 folded in (§3, §5–§9, §13, §15, Appendix A). Result codes become data: per-connector registry (migration 000023) and reference file. The live gateway interprets Nexus answers instead of recording every 2xx as success, logs in for `JWT_PASSWORD_GRANT` (it could not before), and stamps a fresh `partnerTransactionId` per request. Credential submission stores the login it was given (it dropped it). Doubled batch path confirmed. |
