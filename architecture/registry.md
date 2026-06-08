# ZoikoNex Architecture Registry

This registry serves as the central directory and single source of truth for the ZoikoNex platform architecture. It tracks domains, architectural design documents, active reviews, Architecture Decision Records (ADRs), cross-domain dependencies, and known scaling or architectural risks.

---

## 1. Core Architecture Blueprint

### Platform Technology Stack
* **Language:** Go
* **Communication APIs:** gRPC (internal service-to-service), REST (external/gateway ingress)
* **Message Broker:** Apache Kafka (event-driven asynchronous communication)
* **Workflow Engine:** Temporal (distributed stateful workflow orchestration)
* **Databases:** PostgreSQL (Database-per-Domain pattern enforced)
* **Caching Layer:** Redis (distributed cache and session store)
* **Object Storage:** S3 Compatible Storage (minio/AWS S3)
* **Observability:** OpenTelemetry, Prometheus, Grafana, Jaeger (distributed tracing, metrics, logs)
* **Infrastructure:** Docker, Kubernetes, HashiCorp Vault (secrets & encryption management), KMS

### Architectural Core Principles
* **Domain-Driven Design (DDD):** Strict bounded contexts, aggregates, and value objects.
* **Event-Driven Architecture (EDA):** Asynchronous, decoupled, pub-sub messaging.
* **Database-per-Domain:** Domain databases are isolated; no cross-domain SQL joins are permitted.
* **Transactional Outbox:** Guaranteed at-least-once event delivery via transactional outbox table in Postgres.
* **Idempotent Consumers:** Deduplication at consumer ingress to ensure safely retried events.
* **Replay-Safe Events:** Strictly ordered, immutable, and event-store-backed messages.
* **Multi-Dimensional Isolation:** Architectural native support for Multi-Tenant, Multi-Brand, Multi-Region, Multi-Country routing.
* **Financial Correctness:** Zero-loss double-entry bookkeeping, immutability, exact precision math, and rigorous audit trails.

---

## 2. Domain & Bounded Context Map

This table lists the defined domains of ZoikoNex, their bounded contexts, owners, database names, and status.

| Domain | Bounded Context(s) | Database Name | Primary Storage | Messaging Topics | Primary Orchestrator / Workflows | Status |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **Identity & Tenancy** | Tenancy Context, Human Identity Context, Machine Identity Context, Credential Context, Authorization Context, Audit Context | `zoikonex_identity_tenancy` | PostgreSQL, Redis | `tenancy.tenant.provisioned`, `identity.user.suspended`, `identity.policy.updated` | Temporal (TenantProvisionedSaga) | **Implemented (Repository)** |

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

---

## 5. Global Architectural Risk & Debt Ledger

Outstanding risks, scaling challenges, or architectural technical debt identified during reviews.

| Risk ID | Title | Impacted Domain(s) | Severity (High/Med/Low) | Description | Mitigation Strategy / Action Item |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **ZN-RISK-001** | Multi-Tenant Logical Leakage | Identity & Tenancy | High | Logical application filtering of tenant identifiers is vulnerable to developer error. | Propose dynamic Postgres schema isolation option in detailed design phases. |

---

## 6. Registry of Missing Architectural Decisions

Tracks open questions, unmade decisions, or ambiguities identified in reviews that require alignment.

| Dec ID | Decision Area | Impacted Bounded Context(s) | Current Status | Description of Gap | Owner |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **ZN-DEC-001** | JWT Stateless Revocation | Human Identity | Resolved | Redis Bloom Filter with precise cache fallback strategy approved. | Identity & Tenancy Team |
