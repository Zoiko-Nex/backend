# ZoikoNex Architecture Registry

This registry serves as the central directory and single source of truth for the ZoikoNex platform architecture. It tracks domains, architectural design documents, active reviews, Architecture Decision Records (ADRs), cross-domain dependencies, and known scaling or architectural risks.

---

## 1. Core Architecture Blueprint

### Platform Technology Stack

*   **Language:** Go
*   **Communication APIs:** gRPC (internal service-to-service), REST (external/gateway ingress)
*   **Message Broker:** Apache Kafka (event-driven asynchronous communication)
*   **Workflow Engine:** Temporal (distributed stateful workflow orchestration)
*   **Databases:** PostgreSQL (Database-per-Domain pattern enforced)
*   **Caching Layer:** Redis (distributed cache and session store)
*   **Object Storage:** S3 Compatible Storage (minio/AWS S3)
*   **Observability:** OpenTelemetry, Prometheus, Grafana, Jaeger (distributed tracing, metrics, logs)
*   **Infrastructure:** Docker, Kubernetes, HashiCorp Vault (secrets & encryption management), KMS

### Architectural Core Principles

*   **Domain-Driven Design (DDD):** Strict bounded contexts, aggregates, and value objects.
*   **Event-Driven Architecture (EDA):** Asynchronous, decoupled, pub-sub messaging.
*   **Database-per-Domain:** Domain databases are isolated; no cross-domain SQL joins are permitted.
*   **Transactional Outbox:** Guaranteed at-least-once event delivery via transactional outbox table in Postgres.
*   **Idempotent Consumers:** Deduplication at consumer ingress to ensure safely retried events.
*   **Replay-Safe Events:** Strictly ordered, immutable, and event-store-backed messages.
*   **Multi-Dimensional Isolation:** Architectural native support for Multi-Tenant, Multi-Brand, Multi-Region, Multi-Country routing.
*   **Financial Correctness:** Zero-loss double-entry bookkeeping, immutability, exact precision math, and rigorous audit trails.

---

## 2. Domain & Bounded Context Map

This table lists the defined domains of ZoikoNex, their bounded contexts, owners, database names, and status.

| Domain | Bounded Context(s) | Database Name | Primary Storage | Messaging Topics | Primary Orchestrator / Workflows | Status |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **1. Identity & Tenancy** | Tenancy, Human Identity, Machine Identity, Credential, Authorization, Audit, PII Vault | `zoikonex_identity_tenancy` | PostgreSQL, Redis | `tenancy.tenant.provisioned`, `identity.user.suspended`, `identity.policy.updated`, `identity.subject.erased.v1` | Temporal (TenantProvisionedSaga) | **Implemented (Repository)** |
| **2. Product Catalog & Commercial Rules** | Product, Offer, Price Rule, Catalog Version | `zoikonex_product_catalogue` | PostgreSQL | `catalogue.product.published.v1`, `catalogue.price_rule.changed.v1` | — | **Schema Corrected (Migration 000002)** |
| **3. Customer & Account** | Party, Customer, Account, Contact, Address, Payer Relationship | `zoikonex_customer_account` | PostgreSQL | `customer.customer.created.v1`, `customer.account.suspended.v1` | — | **Schema Corrected (Migration 000002)** |
| **4. Order Management** | Order, Order Item, Order Decomposition | `zoikonex_order_management` | PostgreSQL | `ordering.order.confirmed.v1`, `ordering.order.failed.v1` | Temporal (OrderSaga) | **Schema Corrected (Migration 000002)** |
| **5. Provisioning & Inventory** | Provisioning Record, SIM/eSIM/MSISDN, Inventory | `zoikonex_order_management` | PostgreSQL | `provisioning.sim.activated.v1`, `provisioning.record.completed.v1` | Temporal | **Schema Corrected (Migration 000002)** |
| **6. Customer Lifecycle & KYC** | KYC Case, KYC Document, Lifecycle Event | `zoikonex_kyc` | PostgreSQL | `kyc.case.approved.v1`, `kyc.case.rejected.v1` | Temporal (KYCWorkflow) | **Schema Corrected (Migration 000002)** |
| **7. Usage Ingestion & Mediation** | Raw Usage, Normalised Usage, Suspense | `zoikonex_usage` | PostgreSQL | `usage.raw_record.ingested.v1`, `usage.record.normalised.v1`, `usage.record.suspended.v1` | — | **Schema Created (Migration 000001)** |
| **8. Rating & Charging (OCS + Offline)** | Balance Account, OCS Reservation, Rated Charge, Bill Cycle Accumulation | `zoikonex_rating` | PostgreSQL, Redis | `rating.charge.reserved.v1`, `rating.charge.debited.v1`, `rating.usage.rated.v1` | — | **Schema Created (Migration 000001)** |
| **9. Tax & Jurisdiction** | Jurisdiction Policy, Tax Decision | `zoikonex_tax` | PostgreSQL | `tax.decision.recorded.v1` | — | **Schema Created (Migration 000001)** |
| **10. Billing & Invoice** | Bill Cycle, Invoice, Line Item, Credit Note, Debit Note | `zoikonex_billing` | PostgreSQL | `billing.invoice.issued.v1`, `billing.invoice.cancelled.v1`, `billing.credit_note.issued.v1` | Temporal (BillingRunSaga) | **Schema Created (Migration 000001)** |
| **11. Payments** | Payment Intent, Payment Event, Refund, Settlement | `zoikonex_payments` | PostgreSQL | `payment.intent.created.v1`, `payment.authorisation.succeeded.v1`, `payment.capture.succeeded.v1`, `payment.settlement.recorded.v1`, `payment.refund.completed.v1` | — | **Service Built** (hexagonal: domain/usecase/repo/delivery, JWT auth, provider port + simulated adapter, webhook reconciliation, outbox, seed, smoke test, API.INTEGRATION.md) |
| **12. Partner Settlement** | Partner Cost, Revenue Share, Settlement | `zoikonex_settlement` | PostgreSQL | `settlement.partner_cost.recorded.v1` | — | **Schema Created (Migration 000001)** |
| **13. Finance Fabric & Ledger** | Journal Entry, Ledger Line, AR/AP | `zoikonex_finance` | PostgreSQL | `finance.journal.posted.v1` | — | **Schema Created (Migration 000001)** |
| **14. Evidence Ledger** | Evidence Record, Merkle Anchor, Verification Log | `zoikonex_evidence` | PostgreSQL (WORM) | — (no outbound events — append-only API) | — | **Schema Created (Migration 000001)** |
| **15. Revenue Assurance** | Reconciliation Run, Leakage Case | `zoikonex_assurance` | PostgreSQL | `assurance.leakage_case.opened.v1` | — | **Schema Created (Migration 000001)** |
| **16. Dunning, Collections & Disputes** | Dunning Case, Dispute, Write-Off | `zoikonex_dunning` | PostgreSQL | `dunning.case.escalated.v1`, `dunning.case.resolved.v1` | Temporal (DunningWorkflow) | **Schema Created (Migration 000001)** |
| **17. Fraud & Risk** | Fraud Case, Risk Signal, AI Score | `zoikonex_fraud` | PostgreSQL | `fraud.case.opened.v1`, `fraud.risk.signal.received.v1` | — | **Schema Created (Migration 000001)** |
| **18. Integration Ecosystem** | Connector Registry, DLQ, Adapter Contract | `zoikonex_integration` | PostgreSQL | (connector health events) | — | **Schema Created (Migration 000001)** |
| **19. Reporting & Regulatory** | Regulatory Export, Reporting Dataset | `zoikonex_reporting` | PostgreSQL | `reporting.export.ready.v1` | — | **Schema Created (Migration 000001)** |

---

## 3. Architecture Documents & Review Registry

Track of all incoming architecture documents, their status, and reference links to their individual reviews.

| Doc ID | Document Title | Domain / Bounded Context | Date Received | Reviewer | Review Report Link | Status |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **ZN-DOC-001** | Identity & Tenancy Service Architecture | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Review Report ZN-REV-001](file:///d:/Internships/Zoiko/ZoikoNex/architecture/reviews/ZN-REV-001-identity-tenancy.md) | **Approved** |
| **ZN-DOC-002** | Identity & Tenancy Domain Model Specification | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Domain Model Specification](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-domain-model.md) | **Approved** |
| **ZN-DOC-003** | Identity & Tenancy Persistence Design Specification | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Persistence Design Specification](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-persistence.md) | **Approved** |
| **ZN-DOC-004** | Identity & Tenancy Database Design Specification | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Database Design Specification](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-database.md) | **Approved** |
| **ZN-DOC-005** | Identity & Tenancy Event Contract Specification | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Event Contract Specification](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-events.md) | **Approved** |
| **ZN-DOC-006** | Identity & Tenancy gRPC Contract Specification | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [gRPC Contract Specification](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-grpc.md) | **Approved** |
| **ZN-DOC-007** | Identity & Tenancy OAuth2 / OIDC Specification | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [OAuth2 / OIDC Specification](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-oauth-oidc.md) | **Approved** |
| **ZN-DOC-008** | Identity & Tenancy Frontend Integration Contract | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Frontend Integration Contract](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-frontend-contract.md) | **Approved** |
| **ZN-DOC-009** | Identity & Tenancy Service Build Plan | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Service Build Plan](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-implementation-plan.md) | **Approved** |
| **ZN-DOC-010** | Identity & Tenancy Proto Design Specification | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Proto Design Specification](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-proto-design.md) | **Approved** |
| **ZN-DOC-011** | Identity & Tenancy Repository Build Plan | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Repository Build Plan](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-repository-plan.md) | **Approved** |
| **ZN-DOC-012** | Identity & Tenancy Protobuf Definitions Schema | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Protobuf Definitions Directory](file:///d:/Internships/Zoiko/ZoikoNex/proto/zoikonex/) | **Approved** |
| **ZN-DOC-013** | Identity & Tenancy SQL Schema Migrations | Identity & Tenancy | 2026-06-02 | ZoikoNex Arch Office | [Database Migrations Directory](file:///d:/Internships/Zoiko/ZoikoNex/services/identity-tenancy/migrations/) | **Approved** |
| **ZN-DOC-014** | Platform Interface and Event Control Governance | Global / BSS | 2026-06-04 | ZoikoNex Arch Office | [Platform Interface & Event Spec](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/platform-interface-control-spec-v2.3.md) | **Approved** |
| **ZN-DOC-015** | AI Build Contract | Global / BSS | 2026-06-08 | ZoikoNex Arch Office | [AI Build Contract](file:///d:/Internships/Zoiko/ZoikoNex/architecture/ai-build-contract.md) | **Approved** |
| **ZN-DOC-016** | 18-Domain Ownership Map | Global / BSS | 2026-06-08 | ZoikoNex Arch Office | [18-Domain Ownership Map](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/18-domain-ownership-map.md) | **Approved** |

---

## 4. Architecture Decision Records (ADRs)

Registry of architectural decisions that affect the entire platform or multiple domains.

| ADR ID | Title | Domain | Date Approved | Status | Source/Ref |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **ZN-ADR-002** | Transactional Outbox Polling Strategy | Identity & Tenancy | 2026-06-02 | **Accepted** | [Outbox Polling](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-domain-model.md#zn-adr-002-transactional-outbox-polling-strategy) |
| **ZN-ADR-003** | Dynamic PolicyHMAC Verification Keys | Identity & Tenancy | 2026-06-02 | **Accepted** | [Policy Signature](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-domain-model.md#zn-adr-003-dynamic-policyhmac-verification-keys) |
| **ZN-ADR-004** | Concurrency Control Strategy | Identity & Tenancy | 2026-06-02 | **Accepted** | [Concurrency Control](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-persistence.md#zn-adr-004-concurrency-control-strategy) |
| **ZN-ADR-005** | Tenant Schema Separation Strategy | Identity & Tenancy | 2026-06-02 | **Accepted** | [Tenant Schema](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-persistence.md#zn-adr-005-tenant-schema-separation-strategy) |
| **ZN-ADR-006** | Platform Interface & Event Contract Authority (v2.3) | Global / BSS | 2026-06-04 | **Accepted** | [Platform Interface & Event Spec](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/platform-interface-control-spec-v2.3.md) |
| **ZN-ADR-007** | **[P0]** Tenancy and Data Residency Model | Global | 2026-06-12 | **Accepted** | [ZN-ADR-007](file:///d:/Internships/Zoiko/ZoikoNex/architecture/adr/ZN-ADR-007-tenancy-data-residency.md) |
| **ZN-ADR-008** | **[P0]** Prepaid Online Charging vs. Postpaid Offline Charging Split | Rating & Charging | 2026-06-12 | **Accepted** | [ZN-ADR-008](file:///d:/Internships/Zoiko/ZoikoNex/architecture/adr/ZN-ADR-008-prepaid-postpaid-charging-split.md) |
| **ZN-ADR-009** | **[P0]** Source-of-Truth Ownership Enforcement | Global | 2026-06-12 | **Accepted** | [ZN-ADR-009](file:///d:/Internships/Zoiko/ZoikoNex/architecture/adr/ZN-ADR-009-source-of-truth-ownership-enforcement.md) |
| **ZN-ADR-010** | **[P0]** Event Reliability: Transactional Outbox & Schema Registry | Global | 2026-06-12 | **Accepted** | [ZN-ADR-010](file:///d:/Internships/Zoiko/ZoikoNex/architecture/adr/ZN-ADR-010-event-reliability-outbox-schema-registry.md) |
| **ZN-ADR-011** | **[P0]** Money and Currency Standard | Global | 2026-06-12 | **Accepted** | [ZN-ADR-011](file:///d:/Internships/Zoiko/ZoikoNex/architecture/adr/ZN-ADR-011-money-currency-standard.md) |
| **ZN-ADR-012** | **[P0]** Evidence Ledger Cryptography | Evidence Ledger | 2026-06-12 | **Accepted** | [ZN-ADR-012](file:///d:/Internships/Zoiko/ZoikoNex/architecture/adr/ZN-ADR-012-evidence-ledger-cryptography.md) |
| **ZN-ADR-013** | **[P0]** Privacy vs. Immutability: PII Vault and Crypto-Shredding | Identity & Tenancy / Global | 2026-06-12 | **Accepted** | [ZN-ADR-013](file:///d:/Internships/Zoiko/ZoikoNex/architecture/adr/ZN-ADR-013-privacy-vs-immutability-pii-vault.md) |
| **ZN-ADR-018** | **[P0]** Standards for High-Density & Secure API Delivery | Global | 2026-06-23 | **Accepted** | [ZN-ADR-018](file:///d:/Internships/Zoiko/ZoikoNex/architecture/adr/ZN-ADR-018-lean-api-delivery-standards.md) |

---

## 5. Global Architectural Risk & Debt Ledger

Outstanding risks, scaling challenges, or architectural technical debt identified during reviews.

| Risk ID | Title | Impacted Domain(s) | Severity (High/Med/Low) | Description | Mitigation Strategy / Action Item |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **ZN-RISK-001** | Multi-Tenant Logical Leakage | Global | High | Logical application filtering of tenant identifiers is vulnerable to developer error. | **RESOLVED:** ZN-ADR-007 mandates infrastructure-level residency enforcement (DB-per-region), Row-Level Security policies, and CI tenant-filter check. |
| **ZN-RISK-002** | Charging Split Not Proven End-to-End | Rating & Charging | Critical | OCS (prepaid) and offline rating paths not yet implemented. No end-to-end reserve→debit or usage→rated-charge flow proven. | **OPEN:** ZN-ADR-008 signed. Phase 3 delivers rating-charging service. Proof via integration test before billing service is wired. |
| **ZN-RISK-003** | Evidence Ledger Not Yet Cryptographic | Evidence Ledger | Critical | No evidence ledger service exists. Financial records have no tamper-detection or chain continuity proof. | **OPEN:** ZN-ADR-012 signed. Phase 4 delivers evidence-ledger service. Chain tamper test required before first financial go-live. |
| **ZN-RISK-004** | PII Stored as Plaintext in Domain Tables | Customer & Account / KYC | High | `customer.parties` and `kyc.cases` contain raw PII fields (first_name, last_name, date_of_birth) that violate ZN-ADR-013. | **OPEN:** Migration 000002 adds pii_token column. Migration 000003 (vault back-fill and column removal) planned for Phase 3. |
| **ZN-RISK-005** | No Shared Money Library — Float Risk | Global (all new services) | High | Without a shared `packages/platform/money` type, each team may independently choose float64 for monetary values. | **MITIGATED:** `packages/platform/money` package created. CI `check-money-types.sh` active. All new services must import this package. |

---

## 6. Registry of Missing Architectural Decisions

Tracks open questions, unmade decisions, or ambiguities identified in reviews that require alignment.

| Dec ID | Decision Area | Impacted Bounded Context(s) | Current Status | Description of Gap | Owner |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **ZN-DEC-001** | JWT Stateless Revocation | Human Identity | Resolved | Redis Bloom Filter with precise cache fallback strategy approved. | Identity & Tenancy Team |

---

## 7. Canonical Service Port Map

Single source of truth for service network ports. Every domain is an owned
source-of-truth service with a unique, non-conflicting HTTP (REST gateway) and
gRPC (internal) port. **Locked** ports back live frontend integrations and must
not change. Service `config.go` defaults, `Dockerfile` `EXPOSE`, and
`docker-compose.yml` mappings must all agree with this table.

| Domain | Service | HTTP | gRPC | Status |
| :--- | :--- | :--- | :--- | :--- |
| 1. Identity & Tenancy | `identity-tenancy` | 8080 | 50051 | **Locked** |
| 3. Customer & Account | `customer-account` | 8081 | 50052 | **Locked** |
| 2. Product Catalogue & Commercial | `product-catalogue-commercial` | 8082 | 50053 | **Locked** |
| 4. Order Management & Provisioning | `order-management-provisioning` | 8083 | 50054 | **Locked** |
| 13. Finance Fabric & Ledger | `finance-fabric-ledger` | 8084 | 50055 | **Locked** |
| 7. Rating & Charging | `rating-charging` | 8085 | 50057 | Active |
| 12. Partner Settlement | `partner-settlement` | 8086 | 50063 | **Locked** |
| 15. Revenue Assurance | `revenue-assurance` | 8087 | 50062 | **Locked** |
| 10. Tax & Jurisdiction | `tax-jurisdiction` | 8089 | 50065 | Active |
| 17. Fraud & Risk | `fraud-risk` | 8090 | 50061 | Active |
| 5. Customer Lifecycle & KYC | `custmr-lfc-kyc` | 8091 | 50059 | Active |
| 8. Billing & Invoice | `billing-invoice` | 8092 | 50058 | Active |
| 14. Evidence Ledger | `evidence-ledger` | 8093 | 50056 | Active |
| 6. Usage Ingestion & Mediation | `usage-ingestion-mediation` | 8094 | 50064 | Planned |
| 16. Dunning, Collections & Disputes | `dunning-collections-disputes` | 8095 | — (HTTP only) | Active |
| 9. Payments | `payments` | 8096 | 50066 | Active |
| 18. Integration Ecosystem | `integration-ecosystem` | 8097 | 50067 | Planned |
| 19. Reporting & Regulatory | `reporting-regulatory` | 8098 | 50068 | Planned |

**Reserved / infrastructure (host ports):** PostgreSQL `5432`, Redis `6379`,
Temporal `7233`, Temporal UI `8088`, Kafka `9092`, Schema Registry `8099`
(host-mapped → container `8081`, remapped to free `8081` for Customer & Account).

**Rules:**
* `8088` is reserved for Temporal UI — no application service may use it.
* `8085` is the single gap in the locked 8080–8087 block and is assigned to
  Rating & Charging.
* New application services take the next free port from `8096` upward (HTTP) and
  `50064` upward (gRPC), and must be recorded here before merge.
* Schema Registry's internal listener stays `8081` for the Kafka network; only
  its host mapping moved to `8099`.
