# ZN-INT-IDD-001 — Nexus (MVNOC / T-Mobile MVNO Enablement Platform)

| Field | Value |
|---|---|
| **IDD reference** | `ZN-INT-IDD-001` |
| **IDD version** | `0.8.0` (DRAFT — not certified, not activatable) |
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

They are nonetheless served by **one connector**, because the capability matrix
is keyed `UNIQUE (connector_id, operation_name)` — two connectors would mean
registering and certifying the same ~46 operations twice and watching them
drift. The connector is declared `scope_type = PARTNER` (INT-ARC-015), with one
credential per tenant (INT-TEN-002).

Credentials live at
`zoikonex/tenants/{tenant_id}/connectors/{connector_id}/{environment}` — the path
is derived, never supplied by a caller, so one tenant cannot read another's.

⛔ **Open:** does Nexus expose any subaccount or brand dimension? Nothing in the
endpoint catalogue suggests one; everything keys off MSISDN/ICCID. If it does
not, a shared credential across sub-brands is only safe for **outbound** calls,
where ZoikoNex initiates and therefore already knows the tenant. See §7.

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

⛔ **Open:** confirm the pods' egress actually presents as `136.114.16.250`. This
is NAT/gateway configuration, not something the application-level egress guard
controls, and it will fail as an opaque connection reset rather than a clear
error if wrong.

## 6. Endpoint surface

13 categories. The source document estimates "~46 operations"; enumerating it
gives **50**, of which `POST /auth/login` is excluded — it is how the connection
authenticates rather than a business operation, and it is handled by
`TokenProvider`, which resolves the credential itself. That leaves **49
registrable operations**, all catalogued in
`internal/adapter/nexus/catalog.go` (phase 4).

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
| `READ` | 17 | **yes** | no side effect |
| `CONFIG` | 6 | no | changes subscriber configuration |
| `MUTATE_REVERSIBLE` | 3 | no | changes service state |
| `NOTIFY` | 1 | no | a duplicate SMS is visible to the customer |
| `COMMERCIAL` | 6 | no | a duplicate charges twice |
| `MUTATE_IRREVERSIBLE` | 12 | no | no second call undoes it |
| `BATCH_SUBMIT` | 4 | no | blast radius is the batch, not one subscriber |

INT-API-015 permits an automatic retry of a state-changing call only where
idempotency is proven, and §6's `partnerTransactionId` question is still open. So
nothing that mutates may be retryable yet. **Confirming Nexus deduplicates can
relax this; it cannot make it stricter.**

The effect class is recorded in the catalogue alongside the resulting
`is_retryable`, so a later reader can tell whether a `false` was reasoned about
or merely copied.

### One path is registered as documented, not as it probably should be

`GET /subscriber/subscriber/sim/batch/id/{id}` — "subscriber" doubled, where every
sibling batch-status path has it once. It is registered **exactly as the source
document gives it** and flagged `PathUnverified`.

Silently correcting it would fail as a 404 that looks like a missing batch;
silently keeping it without a flag would leave the next reader to rediscover the
oddity. ⛔ Confirm against the live spec.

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
(INT-API-009). It carries the ZoikoNex idempotency key, so a retry is attributable
on both sides of the boundary.

⛔ **Open:** confirm with MVNOC whether Nexus actually *deduplicates* on
`partnerTransactionId` or merely echoes it for tracing. This decides INT-API-015:
a state-changing call may be retried automatically **only** where idempotency is
proven by ZoikoNex or by provider contract. If Nexus only echoes it, every
state-changing operation is classified non-retryable and an ambiguous outcome
must go to `OUTCOME_UNKNOWN` and be resolved by a status query.

### eSIM specification pinning

INT-TEL-007 requires the exact contracted RSP version to be pinned, not
"latest". The eSIM endpoints imply consumer RSP (SGP.22).

⛔ **Open:** get the exact SGP.22 version MVNOC implements and record it in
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

⛔ **Open — decides whether §17.1 applies:** does Nexus push any asynchronous
callback (port completion, eSIM install confirmation, suspension)? Nothing in the
catalogue is a webhook.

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

`internal/adapter/nexus/resultcode.go`. Classification is on the **result code**;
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

⛔ **Still open:** pull the live taxonomy from
`GET /result_code/all_result_code_examples` and populate the table. G1 cannot pass
until the codes an operator will actually see are classified rather than
unmapped.

## 9. Rate limits, timeouts, bulkheads

⛔ **Open — every value below is a placeholder pending MVNOC confirmation.** They
are recorded as data on the connector row (INT-API-018), not as code constants.

| Control | Placeholder | Standard |
|---|---|---|
| Requests/minute | unknown | INT-API-018 — enforced client-side before dispatch |
| Concurrency | 10 in-flight | INT-API-019 — partner bulkhead |
| Timeout | 5000 ms (registry default) | INT-API-014 |
| Retry | 3 attempts, exponential + jitter, retryable classes only | INT-API-014/015 |
| Circuit breaker | ≥50% failure over 20 attempts | INT-REL-001 |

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

⛔ There is no reconciliation engine in `integration-ecosystem`. A registered
profile will therefore record `ENGINE_UNAVAILABLE` and raise a P1 rather than
report a match nobody computed. That is the honest state and it is a **known
gap**, not a defect in this IDD.

## 12. Certification gates (INT-LCM-004)

| Gate | Status | Blocker |
|---|---|---|
| G1 Contract | ◐ | All 49 operations catalogued with retryability derived from effect class (phase 4). Still blocked on the result-code taxonomy (§8) and `partnerTransactionId` semantics |
| G2 Security | ◐ | Credentials reported rotated 31 Aug (unverified from here — the readiness report reads recorded credential state rather than asserting either way). Egress IP still unconfirmed (§5) |
| G3 Tenancy | ◐ | Outbound resolution ready; inbound undecided (§7) |
| G4 Canonical | ◐ | Contract, ACL and mapping registry all implemented. Needs the actual T-Mobile plan codes and SOCs entered and attested by a second identity — the registry refuses to resolve through an unregistered mapping, so an activation still cannot resolve a plan until they are |
| G5 Reliability | ◐ | Classification implemented and conservative: writes are non-retryable and uncertain writes are `OUTCOME_UNKNOWN`. Confirming `partnerTransactionId` deduplicates could relax this; it cannot make it stricter |
| G6 Reconciliation | ◐ | All three legs implemented. finance-fabric-ledger now exposes `GET /v1/reconciliation/journal-entries`, and the ledger pairing matches on `correlation_id` since the ledger has never seen an idempotency key. Full coverage requires `LEDGER_URL` and `LEDGER_SERVICE_TOKEN` in the deployment; without them the leg reports unavailable and a run records INCOMPLETE_COVERAGE |
| G7 Operations | ◐ | Runbook §8 written; independent disablement available (kill switch, per-operation revocation); readiness computed from code. Alert thresholds still impossible — the provider's rate limits are undocumented, so there is no number to alert against |
| G8 Resilience | ⛔ | Dependency-failure and restart behaviour |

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

### G1 contract corpus — empty, deliberately

`internal/adapter/nexus/testdata/` holds no fixtures, and `nexus_contract_test.go`
**skips with a stated reason** rather than passing.

Nexus has been observed answering once: `105 — subscriber is not valid` on 27 Aug
2026. What was recorded was the *meaning* of that answer, not its JSON — no field
names, no envelope shape. Writing fixtures from that would mean testing the
adapter against my own invention: the suite would pass, the corpus would look
complete, and the first real call would fail on a field nobody had seen.

That directory's README lists exactly what must be captured, in priority order,
and the corpus manifest in the test file enforces that a captured fixture is
actually exercised and that each operation has both a success and a failure case.

**Priority 1 is one call:** `GET /result_code/all_result_code_examples`. Its
response turns most of the classifier's UNMAPPED paths into real classifications
and is the largest single unblock available.

## 13. Open items, consolidated

**Blocking (ops):**
1. Rotate both passwords — 1-hour window, INT-LCM-005. ⛔
2. Confirm pod egress presents as `136.114.16.250`. ⛔
3. Test MSISDN + ICCID from MVNOC. ⛔
4. Confirm Zoiko Mobile and DriverX Mobile tenants exist in `identity-tenancy`. ⛔

**Blocking (questions for MVNOC):**
5. Does `partnerTransactionId` deduplicate, or only trace? ⛔ *(decides retryability of every write)*
6. Any asynchronous callbacks? ⛔ *(decides poll vs webhook)*
7. Any subaccount / brand dimension? ⛔
8. Exact SGP.22 version. ⛔
9. Documented rate limits. ⛔

**Blocking (internal):**
10. Result-code taxonomy → classification map. ⛔
11. Named compliance owner for US portability. ⛔
12. Confirm `GET /subscriber/subscriber/sim/batch/id/{id}` — the doubled path
    segment (§6). ⛔

## 14. Revision history

| Version | Date | Change |
|---|---|---|
| 0.1.0 | 2026-08-31 | Initial DRAFT. Registry fit landed (migration 000019: `MVNE_PLATFORM`, `JWT_PASSWORD_GRANT`, per-tenant credentials). Adapter not built; no gate passed. |
| 0.2.0 | 2026-08-31 | Phase 2: token lifecycle implemented and tested (33 cases). Per-tenant token cache, single-flight login, exp-claim-aware expiry, failure classification. Login response shape still unpinned. No gate passed. |
| 0.3.0 | 2026-08-31 | Phase 3: canonical provisioning contract, ACL and result-code classification (59 cases in the adapter package). `OUTCOME_UNKNOWN` added to the canonical error set. G4 and G5 move to partial; G1 still blocks on the taxonomy. |
| 0.4.0 | 2026-08-31 | Phase 4: all 49 operations catalogued and bulk-registrable, retryability derived from effect class, reads ordered first for certification. Corrects the operation count from the estimated ~46. One path flagged unverified. G1 moves to partial. |
| 0.5.0 | 2026-08-31 | Phase 5/7: contract-test harness and corpus manifest (corpus deliberately empty and skipping, not passing); certification readiness computed from code and served; runbook §8. G7 moves to partial. Certification itself remains blocked on the four ops items in §13. |
| 0.6.0 | 2026-08-31 | Mapping registry implemented (migration 000020): versioned MappingDefinitions with entries, second-identity registration, bidirectional uniqueness, deactivation rather than deletion. Closes the code half of G4; what remains there is data — the plan codes themselves. |
| 0.7.0 | 2026-08-31 | Reconciliation engine implemented (migration 000021): two legs, coverage recorded so a partial comparison cannot be reported as a match, exceptions with materiality and aging. G6 moves to partial. Readiness stops asserting credential state and reads it instead, after the rotation made the hardcoded claim wrong. |
| 0.8.0 | 2026-08-31 | Third reconciliation leg: finance-fabric-ledger exposes a windowed read and integration-ecosystem consumes it over HTTP. Per-pairing join keys, since the three legs share none. G6's remaining blocker becomes deployment configuration rather than missing code. |
