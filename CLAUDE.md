# CLAUDE.md — ZoikoNex Platform Architecture Rules

> **Authority**: Office of the Global CTO / Global Chief Solutions Architect / Global Product Development Director
> **Platform**: ZoikoNex — AI-powered telecom monetization, OSS/BSS and governed billing platform
> **Operator**: Zoiko Tech Inc, the technology arm of Zoiko Group Inc.
> **Standard**: Tier-1 BSS grade · TM Forum-aligned · Multi-jurisdictional · Multi-currency · Multi-language
> **Status**: Decision-grade. P0 section is a hard gate before further core coding.

---

## Non-Negotiable Principle

Each ZoikoNex domain owns its own data, exposes versioned contracts, publishes events through a transactional outbox, writes verifiable evidence, asks the jurisdiction service what applies, represents money exactly, and never directly mutates another domain's source of truth. Prepaid charges in real time; postpaid accumulates to a cycle. Nothing financial is silently changed — it is reversed, adjusted and evidenced.

---

## 1. What ZoikoNex Is

ZoikoNex is the commercial system of record for a telecom operation. It connects network usage, payment providers, tax providers, KYC vendors, eSIM infrastructure, ERP systems and more into a governed commercial truth.

ZoikoNex owns:
- what the customer bought and under which catalog version
- what usage occurred and what it meant commercially
- what price, currency, tax and rounding policy applied
- what invoice, receipt, credit note or debit note was produced
- what payment was collected and whether it settled
- what partner cost, commission or revenue share applied
- what dispute, refund, chargeback or correction occurred
- what evidence proves the chain later

### What ZoikoNex Must NOT Become

| Must NOT Become | Must Become |
|---|---|
| A simple invoice generator | A governed telecom monetization platform |
| A prepaid top-up app | A prepaid and postpaid charging platform |
| A CRM with billing screens | A commercial system of record |
| A generic subscription billing tool | A telecom billing, rating and settlement platform |
| A tax calculator wrapper | A jurisdiction-aware tax and policy runtime |
| A payment gateway dashboard | A payment orchestration and settlement control layer |
| A connector folder | A governed telecom ecosystem integration hub |
| A reporting layer over CDRs | A revenue assurance and evidence-grade audit platform |
| Microservices with shared tables | Governed domains with source-of-truth boundaries |

---

## 2. 18-Domain Architecture Map

| # | Domain | Service Directory | Primary Ownership | Hard Boundary |
|---|---|---|---|---|
| 1 | Identity, Tenancy & Access | `identity-tenancy` | Login, tenant, brand, roles, admin access, service identities | Owns auth and authz policy. No business domain creates its own identity store. |
| 2 | Customer & Account | `customer-account` | Customer profile, account, party, contact, KYC-facing account context | Owns party/customer truth. Other domains reference account ids. |
| 3 | Product Catalog & Commercial Rules | `product-catalogue-commercial` | Plans, offers, bundles, pricing, catalog versions, eligibility | No order or billing service hardcodes plan logic. |
| 4 | Order Management & Provisioning | `order-management-provisioning` | Order lifecycle, fulfilment orchestration, SIM/eSIM activation state | Uses sagas. No direct billing write. |
| 5 | Customer Lifecycle & KYC | `custmr-lfc-kyc` | Onboarding, KYC status, lifecycle status, account risk flags | KYC decisions evidenced. AI cannot approve KYC directly. |
| 6 | Usage Ingestion & Mediation | `usage-ingestion-mediation` | Raw usage, CDR intake, normalization, dedupe, suspense, recycling | Raw usage is immutable. Bad records go to suspense, not deletion. |
| 7 | Rating & Charging Core | `rating-charging` | Online charging, offline rating, balances, quotas, rated usage | Split real-time prepaid OCS from postpaid accumulation. |
| 8 | Billing & Invoice | `billing-invoice` | Bill cycles, invoice composition, issue status, credit/debit notes | Issued invoices immutable. Corrections by formal workflow only. |
| 9 | Payments | `payments` | Payment intent, auth, capture, settlement, refund, chargeback, dunning | Payment state machine. PCI boundary isolated. |
| 10 | Tax & Jurisdiction Engine | `tax-jurisdiction` | Jurisdiction resolution, tax decisions, invoice language, compliance routing | Billing asks this service. Tax decisions are evidenced. |
| 11 | Partner Settlement | `partner-settlement` | Partner costs, commission, revenue share, settlement | Integrates through contract-managed partner APIs. |
| 12 | Finance Fabric & Ledger | `finance-fabric-ledger` | General ledger, AR/AP, finance truth | Financial records follow Class A rules. |
| 13 | Evidence Ledger | `evidence-ledger` | Append-only evidence, hash chain, Merkle anchoring, verification | Tamper detection. Chain continuity. KMS/HSM signing. |
| 14 | Revenue Assurance | `revenue-assurance` | Revenue leakage detection, assurance reports | RA and Fraud are separate engines with shared case layer. |
| 15 | Dunning, Collections & Disputes | `dunning-collections-disputes` | Dunning workflows, collections, dispute lifecycle | State-machine controlled. |
| 16 | Fraud & Risk | `fraud-risk` | Fraud scoring, case management, risk flags | Produces scored cases. Separate from RA. |
| 17 | Reporting & Regulatory | `reporting-regulatory` | Operational reporting, management dashboards, regulatory exports | Derived Class C stores. Never source of truth. |
| 18 | Integration Ecosystem | `integration-ecosystem` | Connector registry, webhooks, DLQs, partner credentials, contract tests | Owns integration evidence and external contract governance. |

### Schema Ownership

Each domain owns specific database schemas. No other service may CREATE TABLE, INSERT, UPDATE, or DELETE in a schema it does not own. See `architecture/schema-ownership.yaml` for the authoritative map.

---

## 3. P0 Foundational Decisions — Hard Gate

> **Do not exit Phase 0 until all seven P0 decisions are signed as Architecture Decision Records. These define the operating physics of ZoikoNex.**

| ID | Decision | Rule | Definition of Done |
|---|---|---|---|
| P0-1 | Tenancy & Data Residency | Region-pinned databases with `tenant_id` and `brand_id` partitioning, row-level security. Cross-region writes blocked by infrastructure. | ADR signed; residency region stood up e2e; cross-region write rejected at infra level; per-tenant restore test passed. |
| P0-2 | Prepaid vs Postpaid Charging | Online charging for prepaid reserve/debit. Offline rating/accumulation for postpaid bill cycles. Hybrid plans declare route per product. | Prepaid reserves/debits in real time; postpaid accumulates to open bill cycle; both create ledger/evidence records. |
| P0-3 | Source-of-Truth Ownership Map | One owning domain for every truth: customer, catalog, order, SIM/eSIM state, raw usage, rated usage, balance, invoice, payment, tax decision, evidence. | Ownership matrix published; every table tagged with owner; CI blocks cross-domain writes. |
| P0-4 | Event Reliability & Contracts | Transactional outbox in same DB transaction as state change. CDC or outbox poller relay. Schema registry with compatibility gates. | Broker failure loses zero committed events; event replay is safe; breaking schema change fails CI. |
| P0-5 | Money & Currency Standard | Integer minor units or fixed decimal. Never float/double. ISO 4217 on every amount. Documented rounding and FX snapshot policy. | Money lint rule active; reconciliation test proves invoice totals across ≥4 currencies; FX rate id/timestamp captured. |
| P0-6 | Evidence Ledger Cryptography | Append-only WORM service with payload hashes, previous hashes, Merkle roots, `signing_key_id` and KMS/HSM-backed signatures. | Tamper test detects single-record change; chain verification endpoint works; key rotation preserves historical verification. |
| P0-7 | Privacy vs Immutability | PII vaulting, tokens, hashes and crypto-shredding using per-subject encryption keys. | Erasure request renders PII unrecoverable while invoices, ledger continuity and hash verification remain intact. |

---

## 4. P1 Production Requirements

| ID | Requirement | Rule |
|---|---|---|
| P1-1 | Class A/B/C Data Model | Every table tagged Class A, B or C. See Data Class Rules below. |
| P1-2 | Mandatory Schema Baseline | All tables must include the mandatory fields. See Schema Baseline below. |
| P1-3 | Lifecycle State Machines | Declarative state machines for customer, KYC, SIM, eSIM, order, provisioning, usage, rating, invoice, payment, refund, dispute, fraud, AI recommendation and regulatory export. Illegal transitions rejected at service boundary and logged as evidence. |
| P1-4 | Idempotency | Client supplies `Idempotency-Key`. Server stores request fingerprint and response. Replays return cached response with no new side effect. Events dedupe on `event_id`. |
| P1-5 | Sagas & Compensation | Workflow orchestration for long-running cross-domain flows. Each step has compensating action, correlation id and evidence. Mid-flow failure leaves no orphaned SIM, phantom charge or broken ledger. |
| P1-6 | Invoice & Ledger Correction | Issued invoices never edited. Corrections via credit note, debit note, dispute or cancel/reissue workflow only. No code path updates issued invoice monetary fields. |
| P1-7 | Jurisdiction & Tax Runtime | Billing asks the Jurisdiction/Tax Engine for rules. Engine records provider response, policy version, nexus, currency, invoice language, reporting duty, fallback. Changing a tax rule requires zero Billing code change. |
| P1-8 | Payments as Financial Control | Model payment intent, authorization, capture, settlement, refund, chargeback, dunning, reconciliation across rails. Card data stays inside PCI tokenization boundary. |
| P1-9 | Revenue Assurance ≠ Fraud | RA detects leakage; Fraud detects abuse. May share case management but must not be the same engine. |
| P1-10 | Integration Contract Discipline | Every external integration: versioned contracts, webhook rules, retry policy, DLQs, rate limits, sandbox, health checks, contract tests. |
| P1-11 | AI Governance | AI may score, recommend, summarize, simulate, draft. AI must NOT directly mutate Class A records, invoices, payments, tax, KYC, suspensions or regulatory exports. Each AI recommendation carries model version, confidence, explanation and `evidence_id`. |
| P1-12 | Observability & Reconciliation | Structured logs, distributed tracing, metrics, dashboards, alerts for leakage, tax failures, payment failures, provisioning lag, ingestion lag, DLQ growth. Reconciliation break raises alert with e2e trace. |
| P1-13 | Restore & Rollback Taxonomy | Define operational, financial, legal, tenant, brand, jurisdiction, evidence and DR restore types. Class A restore preserves chain continuity. |
| P1-14 | Security Baseline | OIDC/OAuth2 for users, mTLS between services, managed secrets, encryption at rest/in transit, KMS/HSM for keys, PCI segmentation. |

---

## 5. P2 Scale & Tier-1 Maturity Requirements

| ID | Requirement |
|---|---|
| P2-1 | NFR/SLO catalogue: OCS decision latency, API latency, CDR/event throughput, billing run window, ingestion lag, queue depth limits, RPO/RTO by data class, availability targets, DR objectives. |
| P2-2 | TM Forum alignment: Map domains to SID, eTOM, Open APIs, ODA. External APIs default to TMF profiles unless ADR approves deviation. |
| P2-3 | Environment governance: local, shared-dev, QA, staging, pre-prod, production, DR, partner sandbox, tenant demo, load-test. Separate secrets, databases, masking. |
| P2-4 | Resilience drills: Chaos and game-day exercises on event backbone, OCS path, DB failover, evidence ledger verification, recovery. |
| P2-5 | Scale economics: tenant isolation cost, per-tenant data volume, event cost, storage retention, ledger growth, region cost, support burden. |
| P2-6 | Regulatory export maturity: Reproducible, signed, traceable exports linked to source events and policy versions. |

---

## 6. Mandatory Schema Baseline

### Every Table

```
id, tenant_id, brand_id, country_code, jurisdiction_code,
data_residency_region, status, version,
created_at, created_by, updated_at, updated_by,
deleted_at, deleted_by,
correlation_id, causation_id, source_system, trace_id, evidence_id
```

### Class A Extensions

```
ledger_entry_id, policy_version_id, workflow_id, approval_id,
effective_from, effective_to, immutable_after_status
```

### Event Metadata

```
event_id, event_type, event_version, occurred_at, published_at,
producer_service, tenant_id, brand_id, jurisdiction_code,
correlation_id, causation_id, trace_id, idempotency_key,
schema_version, evidence_id
```

### Money Fields

```
amount_minor_units (or fixed_decimal_amount),
currency_code, rounding_policy_id,
tax_amount, net_amount, gross_amount,
fx_rate_id, fx_rate_timestamp (where cross-currency applies)
```

---

## 7. Data Class Rules

| Class | Examples | Update/Delete Rule | Restore Rule |
|---|---|---|---|
| **A — Financial / Legal / Compliance Truth** | Invoices, payments, tax decisions, ledger entries, credit/debit notes, refunds, disputes, KYC approvals, regulatory exports, evidence records | Append-only. No hard delete. Corrections by reversal, adjustment or governed workflow only. | Preserve ledger continuity, evidence chain, policy versions. |
| **B — Operational Truth** | Orders, provisioning state, SIM/eSIM lifecycle, customer lifecycle, support/fraud cases, integration job state | State-machine controlled. Soft delete only. Material changes generate events and evidence. | Preserve lifecycle consistency and downstream event state. |
| **C — Derived / Rebuildable** | Dashboards, aggregates, analytics, AI scores, caches, search indexes, recommendations | Rebuildable from Class A/B. Must carry source ids, model/version, timestamp. | Can be regenerated. Must never overwrite source truth. |

---

## 8. Charging Architecture

### Prepaid — Online Charging (OCS)

```
Service Request → Jurisdiction Check → Balance/Allowance Check → Reservation
→ Authorization → Usage Update → Debit/Refund Unused Reservation
→ Ledger → Evidence → Reconciliation
```

Requirements: balance reservation, quota control, reauthorization, reservation timeout, unused reservation release, duplicate request protection, emergency-service exceptions, fraud checks, real-time latency targets, evidence and ledger writes.

### Postpaid — Offline Charging

```
Usage Event → Ingestion → Mediation → Deduplication → Jurisdiction Resolution
→ Rating → Bill-Cycle Accumulation → Tax → Invoice Composition → Approval
→ Issuance → Payment → Settlement → Reconciliation
```

Requirements: late usage, out-of-order usage, bill cutoffs, re-rating, adjustments, credit notes, debit notes, disputes, write-offs, cancel-and-reissue workflows.

### Hybrid

Hybrid products combine prepaid and postpaid elements. The Product Catalog and charging workflows must explicitly declare which component follows which path. Do not bury hybrid behavior inside rating code.

---

## 9. API Governance Standards

### URI Design
- **External HTTP APIs**: REST (JSON over HTTPS)
- **Internal APIs**: gRPC or REST (performance-dependent)
- **Path Prefix**: `/v{version}/{resource}` (e.g., `/v1/users`). No `/api/v1/`.
- **Resource Plurality**: Always plural nouns

### Mandatory Headers
| Header | Required | Format |
|---|---|---|
| `Authorization` | All protected routes | `Bearer <token>` (RS256 JWT) |
| `X-Tenant-Id` | All tenant-scoped routes | Valid UUID |
| `X-Correlation-Id` | All requests | Valid trace UUID |
| `Idempotency-Key` | Mutations (payments, billing, provisioning, orders) | Client-supplied key |

### Error Envelope
Every non-2xx response must match:
```json
{
  "code": "ERROR_CODE_STRING",
  "message": "Descriptive, human-readable error message",
  "details": {},
  "correlation_id": "cor_uuid_value",
  "retryable": false
}
```

### Pagination
- Offset: `?page=1&page_size=50`
- Cursor: `?cursor=abc123` (preferred for events/large lists)
- Filtering/Sorting: `?status=active&sort=created_at:desc`

---

## 10. Event Contracts

### Naming Convention
```
domain.entity.action.v1
```
Examples: `billing.invoice.generated.v1`, `payment.capture.succeeded.v1`

### Mandatory Event Envelope
```json
{
  "event_name": "domain.entity.action.v1",
  "event_id": "evt_uuid_v4",
  "occurred_at": "ISO-8601-UTC-Timestamp",
  "tenant_id": "tn_uuid_v4",
  "correlation_id": "cor_uuid_v4",
  "payload": {}
}
```

- Integration events must be **payload-complete** (no synchronous callbacks to fetch missing fields)
- All events committed to local database `outbox` table in same transaction as aggregate state change
- **Never** publish to Kafka directly from application thread

---

## 11. Technology Stack

| Area | Standard |
|---|---|
| Language | Go 1.25.0 |
| Architecture | Clean Architecture: `domain/`, `repository/`, `usecase/`, `delivery/` layers |
| Database | PostgreSQL, database-per-domain, strict isolation |
| Cache | Redis |
| Message Broker | Kafka with transactional outbox |
| Auth | OIDC/OAuth2, RS256 JWT (15-min access, rotating refresh) |
| Inter-Service | gRPC with mTLS |
| Containerization | Docker (multi-stage Alpine builds) |
| CI | GitHub Actions |

---

## 12. Service Structure Requirements

Every service in `services/` MUST contain these files and directories. The CI pipeline validates this on every PR.

### Required Files
| Path | Purpose |
|---|---|
| `API.INTEGRATION.md` | Frontend/integration guide with connection, auth, errors, endpoint matrix |
| `Dockerfile` | Multi-stage container build |
| `go.mod` | Go module definition |
| `.env` | Local environment variables (gitignored in production) |

### Required Directories
| Path | Purpose |
|---|---|
| `cmd/server/` | Application entry point (`main.go`) |
| `internal/domain/` | Domain entities, aggregates, value objects |
| `internal/delivery/` | HTTP/gRPC/Kafka handlers |
| `internal/repository/` | Database access layer |
| `internal/usecase/` | Business logic orchestration |
| `migrations/` | SQL migration files (`NNNNNN_description.up.sql` + `.down.sql`) |
| `seed/` | Seed data and `SEED.md` documentation |
| `scripts/` | Service-specific utility scripts |

### API.INTEGRATION.md Required Sections
The document must contain at minimum:
1. **Connection** — base URL, protocol, ports
2. **Headers / Auth** — required headers, auth flow
3. **Error handling** — error envelope reference
4. **Endpoint matrix** — method, path, auth requirements, body, response

### Reference Service
**`services/identity-tenancy`** is the gold-standard reference implementation. Use it as a template when building new services.

---

## 13. Clean Architecture Rules

```
delivery/        ← HTTP handlers, gRPC servers, Kafka consumers
    ↓ calls
usecase/         ← Business logic orchestration
    ↓ calls
domain/          ← Entities, aggregates, value objects, repository interfaces
    ↑ implemented by
repository/      ← PostgreSQL implementations of domain interfaces
```

- **domain/** defines repository interfaces. **repository/** implements them.
- **usecase/** orchestrates domain logic. It calls repository interfaces, not implementations.
- **delivery/** translates external requests (HTTP/gRPC/Kafka) into usecase calls.
- No layer may import a layer above it.
- No cross-domain Go imports between services.

---

## 14. Migration Rules

- Naming: `NNNNNN_description.up.sql` and `NNNNNN_description.down.sql`
- Every `.up.sql` must have a matching `.down.sql`
- Migrations must include mandatory schema baseline fields
- Migrations must include `tenant_id` on every table
- No cross-domain schema writes

---

## 15. Security Rules

- JWT expiry: max 15 minutes for access tokens
- Refresh tokens use rotation (RTR)
- Internal gRPC: mutual TLS (mTLS)
- Tenant isolation: enforced on every request context via `tenant_id` filter
- PCI: card data stays inside payment tokenization boundary
- Secrets: managed, never committed to repo
- Encryption: at rest and in transit

---

## 16. Money Standard

- **Representation**: Integer minor units (`int64` / `BIGINT`) or `fixed_decimal`. **Never** `float32`, `float64`, `FLOAT`, `REAL`, or `DOUBLE PRECISION`.
- **Currency**: ISO 4217 `currency_code` on every monetary value. Do not assume 2 decimal places.
- **Rounding**: Documented `rounding_policy_id` attached to every calculation.
- **FX**: Store `fx_rate_id`, `fx_rate_source`, `fx_rate_timestamp`, `base_currency`, `target_currency`, `rate_used`.
- **CI enforcement**: `scripts/ci/check-money-types.sh` scans for violations.

---

## 17. End-to-End Money Trace

Every monetary outcome must be traceable:

```
Product Rule → Order/Subscription → Provisioning/Activation → Usage Event
→ Mediation → Rating → Tax Decision → Invoice/Receipt → Payment
→ Settlement → Ledger → Revenue Assurance → Evidence
```

If a charge cannot be traced from product rule to evidence, it is not production-grade.

---

## 18. Definition of Done — Master Checklist

- [ ] Every domain has a named owner, primary data tables, API contracts, event contracts, state machine, evidence rules and failure modes
- [ ] Every state-changing API has idempotency rules and replay-safe behaviour
- [ ] Every revenue-bearing event is written through the transactional outbox and replayed safely by idempotent consumers
- [ ] Every financial value uses the platform money standard
- [ ] Every Class A record is append-only or correction-by-reversal
- [ ] Every issued invoice is immutable — corrections create their own records
- [ ] Every tax decision carries jurisdiction inputs, provider response, policy version and evidence id
- [ ] Every payment rail has a lifecycle and settlement reconciliation path
- [ ] Every AI decision is a recommendation unless a governed workflow authorises the action
- [ ] Every restore drill verifies data, ledger continuity, evidence chain, indexes, permissions, tenant isolation and downstream events
- [ ] Every external integration has contract, version, rate limit, retry policy, DLQ, sandbox, credential boundary and health check
- [ ] Every production deployment has logs, metrics, traces, alerts, rollback and tenant-impact visibility

---

## 19. TM Forum Alignment

| ZoikoNex Domain | TM Forum Standard |
|---|---|
| Customer & Account | TMF632 Party, TMF666 Account |
| Product Catalog | TMF620 Product Catalog, TMF679 Product Offering Qualification |
| Order Management | TMF622 Product Ordering, TMF641 Service Ordering |
| Provisioning / Inventory | TMF637 Product Inventory, TMF638 Service Inventory, TMF639 Resource Inventory |
| Usage Ingestion | TMF635 Usage Management |
| Billing & Invoice | TMF678 Customer Bill Management |
| Payments | TMF676 Payment Management |
| Integration Ecosystem | TMF688 Event Management, TMF668 Partnership Management |
| Trouble / Cases | TMF621 Trouble Ticket |

New external APIs should default to TM Forum patterns unless an ADR explains why ZoikoNex must deviate.

---

## 20. No-Build-Without-Decision List

- No customer/account schema finalisation without tenancy and residency ADR
- No billing or charging core without prepaid/postpaid charging ADR
- No financial table implementation without money standard ADR
- No events for revenue-bearing flows without outbox and schema registry ADR
- No ledger or evidence implementation without cryptography and verification ADR
- No privacy-sensitive data model without PII vault and crypto-shredding ADR
- No cross-domain writes without source-of-truth ownership sign-off

---

## References

- **Architecture Registry**: `architecture/registry.md`
- **Interface Spec v2.3**: `architecture/domains/platform-interface-control-spec-v2.3.md`
- **Schema Ownership**: `architecture/schema-ownership.yaml`
- **ADR Templates**: `architecture/templates/adr-template.md`
- **CI Scripts**: `scripts/ci/`
- **Reference Service**: `services/identity-tenancy/`
