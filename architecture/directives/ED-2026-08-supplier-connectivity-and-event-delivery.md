# ED-2026-08 — Supplier Connectivity & Customer Event Delivery

**ZoikoNex Engineering Directive · CTO Ratification and Production Gate**

| Field | Value |
|---|---|
| Directive ID | ED-2026-08 |
| Classification | Tier-1 BSS / OSS Engineering Control — **BINDING ON ENGINEERING** |
| Issued under | CTO authority |
| Captured to repo | 2026-08-10 |
| Status | Active execution control |

> **Provenance note (added on capture, not part of the issued text).** This
> directive was issued to engineering as a document, not committed to the repo.
> It is recorded here verbatim in substance so that implementation work has a
> versioned reference. The controlling baseline it defers to —
> `ZoikoNex-Ecosystem-Engineering-Reference.jsx` **v3.0 (LOCKED)** — **is not
> present in either the backend or frontend repository** (searched 2026-08-10).
> Until v3.0 is committed or otherwise made available to engineering, D-5's
> "locked v1.0 15-field envelope", the 15 capability domains, the 16-API
> write-authority matrix, the NFR register, the secrets/KMS architecture, the
> Event Catalog and the erasure-propagation mechanism cannot be implemented
> without guessing — which DEF-01 and DEF-02 exist to prevent.

## Controlled directive notice

This document is an execution control, not a parallel architecture baseline.
Where it specifies a launch control that is not already explicit in v3.0, the
implementation must be regularized through the applicable ADR before production
when the decision changes a security boundary, funds-flow topology, write
authority, retention model, or other locked architectural invariant.

---

## 0. Executive ratification

**Decision: ISSUE with refinements.** The comparative rebuild is materially
superior to the withdrawn memo, but is not accepted verbatim. This directive
retains all fifteen valid defect corrections and closes the remaining
architecture-review gaps.

**CTO position.** GoLite Mobile may not be activated until the P0 gate in §16 is
evidenced complete. Genuinely non-launch-impacting governance work remains G1;
however, an ADR is automatically promoted to P0 where its unresolved outcome can
change launch security, regulated funds flow, data-retention lawfulness,
cross-domain write authority, or production recoverability.

Six controlling refinements beyond the comparative draft:

- **Provider tenancy is not legal topology.** `tenancy_mode` is retained, but
  funds flow, merchant/regulated role, data-processing role and accounting
  presentation are separately versioned attributes. A provider subaccount is not
  presumed to be a separate legal entity.
- **Accounting review is arrangement-specific.** IFRS 15 / ASC 606
  principal–agent assessment is performed for the specified service and
  commercial arrangement pattern, not once per broad capability class.
- **Webhook mTLS is correctly scoped.** RFC 8705 governs OAuth mutual-TLS client
  authentication and certificate-bound tokens. Generic webhook mutual TLS is a
  TLS/X.509 control and must not be mislabeled as RFC 8705 compliance unless
  OAuth mTLS is actually used.
- **Retry mathematics are coherent.** A single algorithmic 24-hour recovery
  policy replaces the contradictory fixed cumulative schedule plus full-jitter
  formula.
- **Privacy follows the locked erasure mechanism.** Erasure-compatible payload
  retention and minimized evidence are required; no universal per-data-subject
  encryption-key model is invented.
- **Database change control is truly expand–migrate–contract.** Additive schema,
  compatible code, backfill, and later contract/removal are distinct phases, not
  a universal migration-before-code sequence.

---

## 1. Normative priority taxonomy

Only these codes are valid in implementation tickets. "P0 architecture",
"next-phase gate", "P0/P1" and other mixed labels are **prohibited**.

| Code | Meaning | Exit condition |
|---|---|---|
| **P0** | GoLite Mobile production launch blocker | Verified complete before activation; objective evidence linked to the Evidence Ledger / release evidence pack. |
| **P1** | Pre-GA hardening | Complete within 30 calendar days after launch unless a stricter v3.0 requirement applies. |
| **G1** | Governance gate | Resolve through ADR / document control before the next v3.0 wave boundary. Becomes P0 immediately if the unresolved outcome can materially change launch risk. |

---

## 2. Decision summary

| ID | Question | Ratified decision | Priority |
|---|---|---|---|
| D-1 | Architecture authority | v3.0 LOCKED remains the sole baseline. Map deployed services to the **15** capability domains; divergence routes to ADR-010. No re-baselining by memo. | G1 |
| D-2 | Provider tenancy | Three tenancy modes are mandatory connection attributes. Payments default tenant-owned or provider-subaccount. Funds flow, regulated role, processing role and accounting presentation are separate governed attributes. | P0 / G1 |
| D-3 | GoLite supplier scope | Approved Supplier Matrix for `zcg-golite-us` is a launch artefact. Implement only authentication and adapters required by approved suppliers. | P0 |
| D-4 | Canonical provider contract | Build the supplier-agnostic internal contract and anti-corruption adapter boundary now. Do not expose supplier-specific models northbound. | P0 |
| D-5 | Customer event delivery | Tier-1. Use the locked v1.0 15-field canonical event envelope unchanged; delivery-attempt and signature data are transport/delivery records, not payload fields. | P0 |
| D-6 | Retry / endpoint failure | 24-hour automated recovery window, durable queue, jittered exponential backoff, circuit breakers, bulkheads, DLQ/parked state, explicit HTTP taxonomy, SSRF-hardened egress. | P0 |
| D-7 | Production activation | Maker–checker plus mandatory automated qualification. Material transitions and approvals evidenced through the Evidence Ledger / release evidence mechanism. | P0 |
| D-8 | Architecture / security sign-off | Use the existing MADR process. ADR-010+ only. Launch-impacting ADRs are P0; non-launch reconciliation remains G1. | P0 / G1 |
| D-9 | Database change control | Staging first. Expand–migrate–contract. CI/CD verifies schema compatibility and fails closed. Production changes use controlled identities and evidence. | P0 |
| D-10 | Open issues | Verify roles migration physically; keep DriverX inactive until readiness; rotate suspected shared production credential immediately and treat as a security incident until closed. | P0 |

---

## 3. D-1 — Architecture governance: one locked baseline

**RATIFIED:** `ZoikoNex-Ecosystem-Engineering-Reference.jsx` v3.0 (LOCKED) is the
sole authoritative architecture baseline. The prior "19-service estate as
Current-State Architecture of Record" formulation is **withdrawn**.

Capability domains and deployed services are different constructs. Service count
does not by itself prove architectural conflict. The required control is
ownership mapping, not re-baselining.

### 3.1 Domain-to-service ownership map (G1)

- Assign every running service to one accountable primary v3.0 capability
  domain. Secondary dependencies may be recorded, but data ownership and write
  authority must remain unambiguous.
- Record each service's system-of-record tables, canonical write authority under
  the locked 16-API integration contract matrix, produced/consumed events,
  external interfaces, and tenant isolation boundary.
- Where a deployed service cannot be mapped without changing a locked domain
  boundary, data ownership rule or write-authority assignment, raise
  **ADR-010 — Service Estate Reconciliation**.
- Mark older planning documents that conflict with v3.0 as **SUPERSEDED** no
  later than **18 August 2026**; retain only for historical traceability.
- No service is added, merged, split or retired outside an accepted ADR when the
  change affects the locked architecture.

### 3.2 Wave anchoring

Every implementation ticket must carry the exact v3.0 wave reference for the
Integration & Ecosystem work. If the locked wave mandates do not yield an
unambiguous assignment, ADR-010 resolves it before the next wave boundary. G1
unless sequencing changes a launch dependency, in which case P0.

---

## 4. D-2 — Provider tenancy and commercial / regulatory topology

Every provider connection must carry `tenancy_mode` **as data, never as
hard-coded branching**. `tenancy_mode` is *not* a proxy for legal entity status,
funds flow, merchant status, data-controller/processor role, or gross/net revenue
presentation. Those are separately governed, versioned attributes.

| Mode | Relationship / credentials | Metering | Governance note |
|---|---|---|---|
| `ZOIKO_MANAGED` | Zoiko contracts with provider; Zoiko credential scope | Per-tenant operational and commercial consumption attribution | Requires provider contract to permit multi-tenant use and all applicable Finance/Legal/Privacy reviews. |
| `TENANT_MANAGED` | Tenant contracts with provider; tenant-scoped credentials stored under the v3.0 secrets architecture | Operational usage metering; provider cost normally billed directly to tenant unless contract says otherwise | Default for payment acceptance where tenant is merchant/payee; also available for enterprise tax/KYC arrangements. |
| `PROVIDER_SUBACCOUNT` | Zoiko has a platform/master relationship; provider creates a tenant-scoped account/submerchant object | Provider-native tenant attribution plus Zoiko reconciliation | **Not presumed to be a separate legal entity.** Legal/settlement status determined by provider contract and jurisdiction. |

### 4.1 Required topology attributes

| Attribute | Requirement |
|---|---|
| `tenancy_mode` | `ZOIKO_MANAGED` / `TENANT_MANAGED` / `PROVIDER_SUBACCOUNT` |
| `contracting_entity` | Zoiko or tenant legal entity that contracts with the provider |
| `credential_scope` | Platform / tenant / provider-subaccount scoped |
| `funds_flow_mode` | No funds / direct-to-tenant / provider-subaccount settlement / other approved topology |
| `merchant_or_payee_role` | Tenant / Zoiko / provider / N-A — determined by approved commercial and legal structure |
| `regulated_role` | Approved Legal/Compliance classification; **never inferred from `tenancy_mode`** |
| `data_processing_role` | Controller / processor / subprocessor / independent-controller posture as approved |
| `revenue_presentation` | `GROSS` / `NET` / `N-A` / `UNDER_REVIEW`, determined by Finance under the applicable accounting framework |
| `arrangement_version` | Immutable version reference for the commercial/regulatory/accounting assessment |

### 4.2 Payments

Default `TENANT_MANAGED` or `PROVIDER_SUBACCOUNT`. The tenant remains the
merchant/payee unless an explicitly approved commercial and regulatory model says
otherwise; settlement routes to the tenant's designated account. ZoikoNex
orchestrates payment events and reconciliation **without pooling tenant receipts
by default**. No payment funds-flow topology may reach production without a
written Legal/Compliance classification linked to the connection evidence record.

### 4.3 Principal–agent / gross–net accounting

Where Zoiko contracts for a provider service and resells, bundles or meters it to
a tenant, Finance must assess principal-versus-agent presentation for the
specified service and arrangement under the accounting framework used by the
relevant Zoiko reporting entity. Supplier contract terms, control of the
specified service, pricing discretion, inventory/fulfilment exposure and tenant
promise can differ by arrangement. [R7]

- Create a reusable policy determination per capability where possible, but bind
  production enablement to a specific `arrangement_version`.
- Material provider-contract or commercial-model changes trigger reassessment.
- `UNDER_REVIEW` is **fail-closed** for any launch arrangement in which Zoiko
  intends to resell or margin the provider service.

### 4.4 Credential architecture

`TENANT_MANAGED` credentials must use the locked v3.0 secrets/KMS/HSM
architecture; no competing key hierarchy. Mandatory minimum controls:

- Credential entry only through authenticated, authorized, audited tenant or
  controlled operations APIs — never email, ticket comments, chat, source code or
  plaintext configuration.
- Encryption at rest and in transit with demonstrable tenant/environment
  cryptographic separation under the platform secrets design.
- No secret value readable through APIs, logs, support tooling, analytics or
  evidence records after initial submission; only metadata (provider, credential
  type, fingerprint/key ID, `created_at`, expiry, `last_used_at`, status).
- Rotation without planned downtime where the provider supports overlapping
  credentials; create/rotate/revoke actions are evidenced.
- Production credentials are environment-scoped and unavailable on ordinary
  developer workstations.

### 4.5 Capability defaults

| Capability | Default | Control |
|---|---|---|
| Tax | `ZOIKO_MANAGED` where contractually permitted; `TENANT_MANAGED` available | Canonical monetary amounts follow the platform money model, currency exponent and jurisdiction-versioned tax rounding policy. Adapters may transform representation but must not alter the economic amount. |
| Identity / KYC | `PROVIDER_SUBACCOUNT` → `TENANT_MANAGED` → `ZOIKO_MANAGED` | `ZOIKO_MANAGED` only where provider contract and Legal/Privacy/Compliance posture explicitly permit pooled/platform use. |
| Analytics / non-regulated utility | `ZOIKO_MANAGED` | Tenant isolation, usage attribution, purpose limitation and data-processing terms remain mandatory. |
| Payments | `TENANT_MANAGED` or `PROVIDER_SUBACCOUNT` | No pooled tenant receipts or accidental merchant/payfac posture by configuration. |

---

## 5. D-3 — GoLite Mobile Supplier Matrix (P0)

Tenant `zcg-golite-us` cannot be activated until every supplier in launch scope
is represented by an approved Supplier Matrix row. Only authentication methods and
adapters required by approved launch suppliers are P0; speculative provider
support is not.

Required fields: Supplier / legal entity · Capability (Tax / KYC / Payment / eSIM
/ Messaging / Analytics / Other) · Criticality (Tier-1 / Tier-2 / non-critical) ·
`tenancy_mode` · Arrangement version · Environment (Sandbox / Production) ·
Endpoint / region · Authentication · Credential owner / scope · API version
(pinned + deprecation/EOL) · Data classes (personal / restricted flags) · Privacy
posture · Rate limits / quotas · Timeout / retry contract · Inbound provider
webhooks (Y/N + auth) · Sandbox qualified (Y/N + evidence) · Production qualified
(Y/N + evidence) · Financial / funds-flow posture · Principal-agent outcome ·
Fallback · Owner · Evidence ref.

**OAuth note.** RFC 9700 is the current OAuth 2.0 Security BCP and updates
earlier guidance. RFC 8705 applies only when OAuth mutual-TLS client
authentication or certificate-bound tokens are actually used. [R1][R2]

---

## 6. D-4 — Canonical provider contract and adapter boundary (P0)

**Build now.** The internal canonical provider contract is a southbound
anti-corruption boundary isolating ZoikoNex domains and tenants from
provider-specific request/response schemas. It is **not** a TM Forum Open API and
must not be marketed or documented as one.

```
Tenant / ZoikoNex Domain API (TMF-aligned where applicable)
        ↓
Canonical ZoikoNex Provider Contract — stable, versioned, supplier-agnostic
        ↓
Integration & Ecosystem capability
        ↓
Provider Adapter / Anti-Corruption Layer — provider-specific
        ↓
Supplier API
```

TMF632 Party Management and TMF669 Party Role Management may carry
provider/partner entities northbound where v3.0 assigns them, but supplier
adapter schemas remain internal and must obey the locked 16-API write-authority
matrix. [R10]

### 6.1 Adapter obligations

- Contract tests against version-controlled fixtures and provider sandbox schemas
  where available.
- Canonical error taxonomy mapping with retryability classification.
- Correlation / trace propagation and tenant scope on every call.
- Supplier-specific authentication terminates inside the adapter boundary.
- Provider-specific types never escape above the adapter boundary.
- Money transformations preserve the canonical economic amount and obey platform
  currency and jurisdiction rounding rules.
- Explicit timeout, rate-limit and idempotency behaviour per provider.
- API version pinning, deprecation monitoring, controlled upgrade evidence.
- No cross-domain writes beyond the v3.0 integration contract matrix; exceptions
  are ADR-controlled.

### 6.2 Scope discipline

Design so multiple providers, failover and jurisdiction-based routing can be
added without changing tenant-facing contracts. Implement only the adapters the
approved Supplier Matrix requires. A second provider for a capability triggers
active routing/failover implementation unless v3.0 requires it earlier.

---

## 7. D-5 — Customer event delivery: Tier-1 and envelope-safe (P0)

Customer webhooks are **Tier-1** integration infrastructure. The canonical event
body is the **locked v1.0 15-field envelope from v3.0** and its schema registry.
This directive intentionally does not restate those fifteen fields, preventing an
accidental schema fork.

### 7.1 Delivery semantics

- Durable, **at-least-once** delivery. No "exactly once" customer promise.
  Consumers deduplicate using the canonical event identifier scoped to the
  subscription/endpoint.
- The event body is immutable across ordinary retries. Manual replay reuses the
  retained canonical body when legally and operationally available; transport
  timestamp/signature and DeliveryAttempt metadata are newly generated.
- `delivery_attempt`, HTTP response, endpoint, latency, transport signature and
  transport timestamp are **not** canonical event fields — they live in
  DeliveryAttempt / delivery headers.
- **No global ordering guarantee.** Unless an event-family contract in v3.0
  explicitly guarantees ordering, consumers must tolerate duplicates and
  out-of-order arrival. No new sequence field is invented in the locked envelope.
- A webhook 2xx means the tenant endpoint accepted delivery; it does not imply
  any downstream tenant workflow completed.

### 7.2 DeliveryAttempt minimum record

| Field | Requirement |
|---|---|
| `delivery_id` | Stable event-to-subscription delivery instance ID |
| `attempt_id` | Unique attempt record ID |
| `event_id` | Canonical event reference |
| `tenant_id` / `subscription_id` | Scope |
| `endpoint_version` | Versioned endpoint configuration reference |
| `attempt_no` | Monotonic attempt counter for the delivery instance |
| `scheduled_at` / `started_at` / `completed_at` | Timing |
| `outcome_class` | `SUCCESS` / `TRANSIENT` / `CONFIGURATION` / `CONTRACT` / `TERMINAL` / `SECURITY` / `PARKED` |
| `http_status` | Nullable |
| `latency_ms` | Nullable |
| `network_error_class` | Nullable; never raw secret-bearing exception text |
| `breaker_state` | `CLOSED` / `OPEN` / `HALF_OPEN` at attempt time |
| `response_fingerprint` | Optional bounded diagnostic hash/metadata; never full response body by default |
| `evidence_ref` | Release/audit evidence linkage as required |

### 7.3 SLIs before SLOs

Numeric SLO values come from the v3.0 NFR register; where no approved value
exists, ADR-013 / the NFR register must set it after load and fault-injection
evidence. **No contractual webhook SLA is published from this directive alone.**

| SLI | Definition |
|---|---|
| Event capture completeness | Eligible committed domain events with the required transactional-outbox record ÷ eligible committed domain events. The transaction must **fail closed** if the outbox record cannot be persisted. |
| First-attempt latency | Committed outbox/event persistence → start of first external delivery attempt. |
| Recovery-window success | Events reaching 2xx before the 24-hour deadline ÷ events whose endpoint was eligible, with endpoint-attributable exclusion classes reported separately rather than silently removed. |
| Backlog age | Oldest undelivered eligible event age per tenant/endpoint and platform-wide. |
| Park/DLQ rate | Events entering parked/DLQ state per delivered event, classified platform vs endpoint cause. |

### 7.4 P0 platform capabilities

- Transactional outbox → durable queue → isolated delivery workers.
- Signed HTTPS delivery and SSRF-hardened egress (§9).
- Complete DeliveryAttempt history and endpoint health state.
- Per-tenant / per-endpoint metrics, backlog-age alerts, on-call routing,
  tenant-visible diagnostics.
- Authorized replay with reason, actor, scope and evidence; replay never mutates
  the original canonical event.
- DLQ/parked-state handling with controlled recovery; **no silent discard**.
- Schema-version validation/negotiation exactly as defined by the locked envelope
  and developer contract.

---

## 8. D-6 — Retry, recovery, circuit breaking and HTTP policy (P0)

### 8.1 Recovery window and retry algorithm

Automated recovery window is **24 hours from the first failed delivery attempt**.
One coherent algorithm:

```
base        = 30 seconds
cap         = 2 hours
retry_index starts at 1 after the initial attempt
max_delay   = min(cap, base × 2^(retry_index - 1))
next_delay  = Uniform(0, max_delay)      # full jitter
deadline    = first_failed_at + 24 hours

Retry while now + next_delay < deadline.
If no success, make one final eligible attempt at or before the deadline,
unless the endpoint is in a terminal/suspended state.
```

A safety ceiling may prevent pathological scheduler churn, but reaching a ceiling
early must not shorten the 24-hour recovery entitlement: the delivery remains
queued and receives a final deadline attempt. AWS EventBridge is a non-normative
comparator, not the ZoikoNex contract. [R11]

### 8.2 Bulkheads and circuit breaker

- Per-endpoint concurrency default **10 in-flight**, tenant/tier configurable
  through approved policy.
- Per-tenant bulkhead: failing endpoints may not consume global worker capacity
  or block healthy tenants.
- **OPEN** when failure rate ≥50% over the most recent 20 *actual* delivery
  attempts with at least 10 observations. Suppressed calls while OPEN do not
  count as delivery attempts.
- **HALF_OPEN** after 60 seconds with one controlled probe. Three consecutive
  successful probes close the breaker. A failed probe re-opens it and doubles the
  probe interval up to a 15-minute cap.
- Breaker state **never deletes events**. Events remain queued subject to their
  recovery deadline and retention policy.
- Backlog drain after recovery must be rate-limited to avoid a recovery storm and
  must respect tenant/provider limits.

### 8.3 HTTP / transport outcome taxonomy

| Response / condition | Class | Action |
|---|---|---|
| 2xx | Success | Record success; stop automatic retries for that delivery instance. |
| 3xx | Endpoint policy violation | **Never follow redirects.** Treat as misconfiguration/SSRF risk; retry only within the bounded window while alerting the tenant. |
| 400 / 405 / 413 / 415 / 422 and other semantic 4xx | Contract / permanent | Do not hot-loop. Park/DLQ immediately or after one confirmation attempt per endpoint policy; alert with bounded diagnostics. |
| 401 / 403 | Auth / authorization configuration | Alert immediately. Retry sparsely within the 24-hour window only where credential/config repair is plausible; never leak response bodies or secrets. |
| 404 | Ambiguous endpoint state | Retry within the window; if persistent through deadline, park/suspend pending tenant remediation. |
| 408 / 425 / 429 | Transient | Retry. Honour `Retry-After` when applicable and safe, capped by the deadline. [R5] |
| 5xx | Transient service failure | Retry; honour a valid `Retry-After` on 503, capped by deadline. [R4] |
| 410 | Explicit retirement | After **three consecutive** 410s, suspend endpoint and require tenant reconfirmation; retain queued events per policy. |
| TLS certificate validation failure | Security / configuration | **No insecure fallback.** Alert; retry only after configuration changes within deadline. |
| DNS / connect timeout / read timeout / reset | Transient unless security policy says otherwise | Retry under backoff; feed breaker and platform/endpoint cause classification. |
| 409 or provider-specific 4xx | Contract-specific | Default permanent unless the documented tenant endpoint contract explicitly declares a safe retry semantic. |

### 8.4 Replay retention, erasure and evidence

Default customer replay availability is **30 days** unless the controlling v3.0
retention class, tenant policy, jurisdictional rule, legal hold or contract
requires otherwise. "30 days" is not authority to retain personal data
unlawfully. [R8][R9]

- Delivery payloads must participate in the locked v3.0 erasure-propagation
  mechanism. No new universal per-data-subject cryptographic key model.
- Evidence Ledger / delivery evidence stores minimized identifiers, hashes,
  actors, decisions, timestamps and outcomes; it does **not** copy full webhook
  payloads into WORM evidence by default. A hash or token may still be personal
  data if linkable and must be classified accordingly.
- When a payload has been erased or rendered inaccessible, manual replay is
  refused with a governed `PAYLOAD_UNAVAILABLE_ERASURE` (or Event Catalog
  equivalent) status. **The platform must not fabricate an empty business event.**
- Legal holds override ordinary deletion only where the baseline and applicable
  law authorize the hold; the hold itself is evidenced.

---

## 9. Webhook security specification (P0)

Tenant-supplied webhook URLs are untrusted input into a privileged outbound
network path and therefore create SSRF risk. Defence must be application-level
**and** network-level. [R6]

### 9.1 Egress / SSRF controls

- HTTPS only. Default port 443; exceptions require explicit security-approved
  endpoint policy. Credentials in URLs prohibited.
- Validate URL syntax and hostname at registration **and again before delivery**.
- Resolve hostname and validate **every** candidate IP. Block loopback, private,
  link-local, carrier-grade-NAT, multicast, reserved/documentation ranges,
  cloud-metadata addresses and Zoiko internal service/DNS ranges per platform
  egress policy.
- Connection establishment must remain constrained to an IP that passed
  validation; re-resolution repeats validation. **Do not trust DNS validation
  alone.**
- Network egress firewall/policy independently denies prohibited ranges, so
  application validation is not the only barrier.
- **Never follow 3xx redirects.**
- Use dedicated outbound egress/NAT per region with stable published source IP
  sets where the deployment model supports tenant allowlisting.
- TLS certificate and hostname validation mandatory; **no "ignore certificate
  errors" production mode**.
- Endpoint-registration tests include DNS-rebinding, IPv4/IPv6 alternate
  notation, encoded/decimal IP, user-info URL, redirect and metadata-service
  cases.

### 9.2 Authenticity and replay resistance

- **HMAC-SHA-256 over `timestamp + "." + exact raw request body`.**
- Versioned transport headers: `X-ZoikoNex-Timestamp`, `X-ZoikoNex-Signature`,
  and a key/version identifier. The exact header contract is registered in the
  integration specification, not the canonical event envelope.
- Default consumer replay-tolerance window **five minutes**, tenant-adjustable
  only within approved bounds.
- Per-endpoint signing secrets generated with cryptographically secure
  randomness, revealed only at controlled creation/rotation time, stored under the
  platform secrets architecture, never logged.
- Rotation supports **overlapping validity / versioned signatures** so tenants
  migrate without verification downtime; create/rotate/revoke actions evidenced.
- Generic webhook mutual TLS is TLS/X.509 client authentication under the
  platform TLS baseline. RFC 8705 is cited only when OAuth mTLS
  client authentication / certificate-bound tokens are actually in use. [R2][R3]

---

## 10. D-7 — Production supplier activation: maker–checker (P0)

No production supplier connection may be activated by an unrestricted button
press. Every material transition must be represented in the platform Event
Catalog and evidenced through the Evidence Ledger / release-evidence mechanism
without copying secrets or full sensitive payloads.

| Stage | Owner | Exit evidence |
|---|---|---|
| 1. Maker | Integration Engineer | Configure provider, tenant scope, tenancy mode, credentials reference, endpoint and adapter version. |
| 2. Automated qualification | CI / integration qualification service | Authentication, connectivity, contract/schema, negative tests, timeout/rate-limit behaviour, idempotency, sandbox transaction, applicable security checks. |
| 3. Operational validator | QA / SRE | Confirm observability, retries, alerts, runbook, failure behaviour, production support readiness. |
| 4. Business approver | Service / Product Owner | Confirm commercial intent, tenant scope, provider/capability approval, support ownership. |
| 5. Conditional domain approvers | Security / Privacy / Finance / Legal / Compliance | Mandatory where the connection touches new auth/security boundaries, Restricted data, KYC/payments, `ZOIKO_MANAGED` resale, regulated funds flow, or new privacy posture. |
| 6. Checker | Production Release Authority | Activate after all mandatory evidence is present. |

**Hard rule.** The identity that creates or materially changes a production
connection cannot be its final production checker. **RBAC must enforce this
technically.**

---

## 11. D-8 — ADR governance: use the existing MADR process

No parallel architecture sign-off scheme is created. The standing v3.0 MADR
process and accepted ADR series remain authoritative. The originating engineer is
never the sole approver.

| ADR | Subject | Priority | Scope |
|---|---|---|---|
| ADR-010 | Service Estate Reconciliation | G1 | Domain-to-service mapping, ownership/write-authority divergences, wave ambiguity. |
| ADR-011 | Provider Tenancy & Commercial Topology | P0 for launch arrangements introducing new regulated/accounting/funds-flow posture; otherwise G1 | Three tenancy modes plus separate funds-flow/regulatory/accounting attributes. |
| ADR-012 | Canonical Provider Contract & Adapter Boundary | P0 where launch implementation changes a locked domain/write boundary; otherwise G1 ratification | Internal canonical contract, adapter ownership, northbound/southbound boundary. |
| ADR-013 | Webhook Delivery, Security & Retention Architecture | **P0** | At-least-once semantics, delivery records, retry/DLQ, SSRF, signatures, retention/erasure, ordering statement, SLI definitions. |

### 11.1 Reviewer model

Author (responsible engineer/architect) · Technical reviewer (Solution Architect
/ Technical Lead) · Security reviewer (mandatory where security boundary, auth,
secrets, egress or Restricted data is affected) · Domain reviewer (Privacy,
Finance, Compliance, Billing Operations, Legal) · Architecture authority (ARB /
CTO delegate for cross-platform, Tier-0, regulated, data-ownership or
security-boundary decisions). ADR acceptance/rejection and the exact
implementation/release evidence reference are themselves evidenced.

---

## 12. D-9 — Database change control (P0)

The current ability to deploy application code before required schema state exists
is a **release-control defect** and must be closed before GoLite production
activation.

### 12.1 True expand–migrate–contract

| Phase | Rule |
|---|---|
| EXPAND | Introduce additive/backward-compatible schema first (nullable columns, new tables/indexes built safely, dual-write support). Existing production code must continue to operate. |
| DEPLOY COMPATIBLE CODE | Deploy code that operates with old **and** expanded schema states as declared by the release compatibility manifest. |
| MIGRATE / BACKFILL | Move/backfill data with bounded batches, observability, resumability, lock/IO impact controls and verification. |
| CUTOVER | Switch reads/writes to the new representation under feature/config control; verify invariants and rollback/forward-fix route. |
| CONTRACT | Remove old columns/tables/paths only in a later controlled release after all supported code no longer depends on them. |

### 12.2 Release sequence for the two pending migrations

1. Reproduce and validate both migrations in development/integration.
2. Classify each `ONLINE_SAFE` or `REQUIRES_MAINTENANCE` after DDL/lock/duration
   analysis.
3. Apply to staging/pre-production first.
4. Run migration tests, API/domain regressions, tenant-isolation tests and the
   exact GoLite integration path.
5. Exercise recovery / forward-fix. **Do not assume a destructive down-migration
   is a safe rollback strategy.**
6. For additive schema required by new code, apply the production expand step
   through the controlled deployment identity before enabling dependent code.
7. Verify actual schema/data state after execution, not only migration-runner
   exit status.
8. Deploy compatible application release; run smoke tests and monitor.
9. Execute backfill/cutover/contract phases only at the approved later point.
10. Record migration ID/checksum, release ID, executor identity, start/end,
    verification result and evidence reference.

### 12.3 CI/CD fail-closed compatibility control

Every release with schema dependencies must publish a machine-readable
compatibility declaration (e.g. required migration set or accepted schema range).
The pipeline **refuses activation** when production schema state is outside the
declared compatibility. Manual override requires the standing break-glass process
and cannot bypass data-loss/security controls.

---

## 13. D-10 — Outstanding issues

### 13.1 Historic roles migration — verify physically (P0)

For the applicable Django service, verify the expected migration record in
`django_migrations` **and** independently verify the physical schema/data state
and role-assignment behaviour. A recorded migration with missing/partial data
change is still a defect. If absent or incomplete: reproduce in staging →
validate → controlled production correction → regression test → evidence.

### 13.2 DriverX Mobile Inc — configured is not active

Tenant `zcg-driverx-us` remains inactive until its own readiness and activation
controls are complete. Preserve the distinction **SET_UP ≠ APPROVED ≠ ACTIVE**.
Do not infer commercial or operational approval from configuration state.

### 13.3 Suspected shared developer/production credential — presume compromise (P0)

1. Rotate the production credential immediately and revoke its predecessor.
2. Rotate every other environment where reuse is suspected.
3. Update secret-manager references and verify dependent services recover.
4. Search repositories, CI variables, configuration history, tickets, logs and
   developer machines for exposed copies; purge/rotate as required.
5. Review supplier/platform audit logs for anomalous use during the exposure
   window.
6. Open/close the event through the standing security-incident and evidence
   process.
7. Prevent recurrence with environment-scoped issuance and short-lived/rotatable
   credentials where the supplier supports them.

---

## 14. Evidence and audit requirements

Required semantic evidence categories; final event names and payloads must be
registered in the v3.0 Event Catalog / Evidence Ledger schema (no second event
schema).

| Evidence family | Minimum semantics |
|---|---|
| Provider connection lifecycle | Create/configure, qualification result, approval(s), activate, suspend, retire, owner/mode changes |
| Credentials | Create reference, rotate, revoke, compromise response — **never secret value** |
| Supplier qualification | Test suite version, result digest, sandbox/prod target, adapter version, approvers |
| Webhook endpoint | Register/change/suspend/reactivate, signing-key lifecycle, security validation outcome |
| Replay / DLQ | Replay request/approval/result; park/DLQ entry/recovery; erasure-unavailable result |
| Database | Migration/checksum, schema verification, release compatibility check, executor identity |
| ADRs | Acceptance/rejection/supersession, version, approvers, linked implementation/release |
| Security | SSRF control changes, credential incidents, break-glass use, certificate/auth changes |
| Finance / Legal | Arrangement-version approval, funds-flow/regulatory classification reference, principal-agent/gross-net decision reference |

---

## 15. Execution ownership

| Owner | Accountability |
|---|---|
| Global CTO / delegated ARB | Architecture authority; resolve escalated P0/G1 decisions; approve cross-platform/security-boundary ADRs. |
| Integration & Ecosystem Lead | Supplier matrix, canonical contract, adapters, connector lifecycle. |
| Platform / SRE | Delivery queue/workers, egress controls, observability, circuit breakers, CI/CD migration controls, production readiness. |
| Security | Secrets, auth, SSRF, TLS/signing, security qualification, credential incident closure. |
| QA | Contract/negative/fault tests, maker-checker negative tests, migration regression, launch evidence pack. |
| Product / Service Owner | Commercial use-case approval, tenant launch scope, provider capability intent. |
| Finance | Principal-agent / gross-net presentation and cost attribution. |
| Legal / Compliance / Privacy | Funds-flow/regulatory classification, privacy posture, KYC/payment controls, retention/erasure exceptions. |
| Production Release Authority | Final checker for activation after evidence complete. |

---

## 16. GoLite Mobile production gate — `zcg-golite-us`

**NO-GO by default.** Every P0 row must be evidenced complete. "Works in staging"
is not a substitute for the stated verification.

| # | Gate | Verification |
|---|---|---|
| 1 | Supplier Matrix complete and approved | All launch suppliers, tenancy/topology, auth, versions, data classes, owners, qualification and evidence references complete. |
| 2 | Launch arrangement reviews complete | Legal/Compliance funds-flow/regulatory classification; Finance gross/net decision for applicable `ZOIKO_MANAGED` resale; no `UNDER_REVIEW` launch posture. |
| 3 | Required adapters and canonical contract live | Contract tests green; no supplier-specific type leakage; write authority conforms to v3.0 matrix. |
| 4 | Two pending database changes controlled | Staging passed; production schema compatibility verified; release pipeline cannot outrun schema state. |
| 5 | Historic roles migration verified | `django_migrations` + physical state + role-assignment regression evidence. |
| 6 | Suspected shared credential closed | Production and affected credentials rotated/revoked; audit review complete; incident evidence linked. |
| 7 | Webhook delivery core complete | Locked v1.0 envelope preserved; DeliveryAttempt separation; at-least-once semantics; durable queue; authorized replay; DLQ/parked state. |
| 8 | Retry and isolation controls pass | 24-hour algorithm, breaker, bulkhead, backlog drain, HTTP taxonomy, transient/permanent behaviour tested. |
| 9 | Webhook security controls pass | SSRF adversarial tests, no redirects, egress firewall, TLS validation, HMAC timestamp/replay resistance, key rotation. |
| 10 | Maker-checker enforced | Negative test proves maker cannot self-approve; mandatory automated qualification and approver evidence exist. |
| 11 | GoLite supplier qualification passed | Sandbox and production-target qualification records green; support/runbook/on-call ownership confirmed. |
| 12 | Observability / incident readiness | Per-endpoint health, backlog age, DLQ, breaker, delivery latency, error class, supplier dependency alerts and runbook tested. |
| 13 | Launch-impacting ADRs accepted | ADR-013 accepted; ADR-011/012 accepted where launch introduces the governed boundary/topology. |
| 14 | Security release gate | No open Critical findings. High findings require written time-bound risk acceptance and must not concern tenant isolation, secrets exposure, auth bypass, funds flow or webhook SSRF. |
| 15 | Release/recovery evidence complete | Release manifest, schema compatibility, rollback/forward-fix route, production smoke tests, named launch owner, go/no-go record. |

---

## 17. P1 pre-GA hardening — within 30 days of launch

- Calibrate webhook SLO targets and error budgets from production telemetry and
  fault-injection results; update the v3.0 NFR register through its governance
  path.
- Run sustained endpoint-outage, DNS-failure, provider-throttle, queue-backlog
  and regional-egress fault exercises; validate recovery and tenant isolation.
- Complete customer-facing webhook delivery diagnostics: event status, endpoint
  health, last success/failure, bounded error class, replay request workflow,
  secret-rotation guidance.
- Automate provider API deprecation/EOL monitoring and owner alerts.
- Validate DR restore of delivery state, DLQ/parked messages, endpoint
  configuration and evidence linkage.
- Review default concurrency/breaker thresholds against real tenant traffic and
  tune by service tier without weakening isolation.
- Complete platform-wide tenancy-mode adoption plan for non-GoLite connectors and
  reconcile legacy provider credentials into the controlled model.

---

## Appendix A — Prior draft defect disposition

All fifteen defects from the comparative review of the withdrawn memo are
accepted and resolved: DEF-01 baseline usurpation (v3.0 sole baseline, ADR-010) ·
DEF-02 event envelope fork (locked 15-field envelope referenced, not restated) ·
DEF-03 canonical naming (**GoLite Mobile Inc / `zcg-golite-us`; DriverX Mobile Inc
/ `zcg-driverx-us`**) · DEF-04 Evidence Ledger absent · DEF-05 erasure vs event
retention · DEF-06 retry arithmetic · DEF-07 SLO without SLI · DEF-08
SSRF/webhook security · DEF-09 duplicate idempotency key · DEF-10 IFRS 15 silence
· DEF-11 no TM Forum mapping · DEF-12 credential architecture undefined · DEF-13
HTTP taxonomy incomplete · DEF-14 priority taxonomy · DEF-15 no wave anchoring.

## Appendix B — Additional corrections to the comparative rebuild

AC-01 provider subaccount is not automatically a distinct legal entity · AC-02
capability-class-only principal/agent assessment is too coarse · AC-03 generic
webhook mTLS is not RFC 8705 mTLS · AC-04 fixed offsets and full jitter cannot
both be normative · AC-05 DNS validation/pinning alone is insufficient · AC-06 no
new universal per-data-subject key model · AC-07 expand–migrate–contract is
multi-release · AC-08 launch-impacting ADRs cannot remain post-launch paperwork ·
AC-09 permanent 4xx must park, not retry · AC-10 at-least-once can reorder ·
AC-11 tenancy_mode ≠ funds flow · AC-12 delivery/evidence metadata is not
presumed non-personal.

## Appendix C — External reference anchors (non-controlling)

| Ref | Source |
|---|---|
| R1 | RFC 9700 — Best Current Practice for OAuth 2.0 Security |
| R2 | RFC 8705 — OAuth 2.0 Mutual-TLS Client Authentication and Certificate-Bound Access Tokens |
| R3 | RFC 9325 — Recommendations for Secure Use of TLS and DTLS |
| R4 | RFC 9110 — HTTP Semantics |
| R5 | RFC 6585 — Additional HTTP Status Codes (429) |
| R6 | OWASP — Server-Side Request Forgery Prevention Cheat Sheet |
| R7 | IFRS Foundation — IFRS 15 Principal versus Agent Considerations |
| R8 | ICO — Right to Erasure |
| R9 | ICO — Storage Limitation |
| R10 | TM Forum — Open API Directory (TMF632, TMF669) |
| R11 | AWS EventBridge — Retry Policy (24-hour backoff/jitter reference point) |

---

## 18. Final doctrine

The v3.0 LOCKED baseline governs; ADRs are the only instrument of architectural
change. ZoikoNex owns stable canonical business contracts; suppliers remain
replaceable behind governed adapters. Tenant money is not pooled into Zoiko's
commercial plane by default. Provider tenancy never substitutes for legal,
funds-flow, privacy or accounting classification. Customer events use the locked
envelope, are delivered durably at least once, and remain replayable only while
lawful payload retention permits. Delivery transport is independently signed,
SSRF-hardened, observable, isolated and recoverable. Production connections
require independent, evidenced approval. Database compatibility is an explicit
release dependency that fails closed. Secrets are environment-isolated and
presumed compromised on credible suspicion. No production decision is implicit;
every material decision has an owner, an approval path, an evidence reference,
and a reversible or explicitly accepted consequence.

**ISSUED UNDER CTO AUTHORITY.** Implementation questions route to the ARB /
designated platform authority. Challenges to locked architecture route to ADR.
