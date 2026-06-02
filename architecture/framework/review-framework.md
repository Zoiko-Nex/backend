# ZoikoNex Architecture Review Framework (ARF)

This framework defines the formal procedures, technical guardrails, and validation checklists used by the **ZoikoNex Architecture Office** to review all incoming architectural designs and system specs. The objective is to maintain strict architectural consistency, protect Domain-Driven Design (DDD) boundaries, and guarantee high availability, security, scalability, and financial correctness.

---

## 1. Architectural Mandates & Guardrails

All ZoikoNex designs must conform to the following hard constraints. Any design violating these guidelines will be flagged with a **Blocker** status during reviews.

### Domain-Driven Design (DDD) Guardrails
1. **Isolated Bounded Contexts:** Every domain service must operate within its strict bounded context. Context maps must show clear Upstream/Downstream relationships and integration patterns (e.g., Shared Kernel, Customer/Supplier, Anti-Corruption Layer).
2. **Entity / Aggregate Boundaries:** Database writes must occur *only* through Aggregate Roots. References to entities in other domains must be by **ID only**, never by database joins or shared pointer/struct mapping.
3. **No Direct Inter-Domain DB Access:** Under no circumstance may one service access the database schema of another service. All cross-domain data needs must be resolved via asynchronous event consumption or synchronous gRPC APIs.

### Event-Driven Architecture (EDA) & Messaging Guardrails
1. **At-Least-Once Delivery & Transactional Outbox:** Services publishing events must utilize the **Transactional Outbox Pattern**. The outbox table must reside in the same PostgreSQL database as the domain state, and changes must be committed in a single local transaction.
2. **Idempotent Consumers:** Consumers must track received event IDs (e.g., using a deduplication table in PostgreSQL or Redis with TTL) to guarantee safe retries.
3. **Replay-Safe Events:** Events must be backward-compatible, payload-complete (or thin-event plus query API, depending on domain characteristics), and strictly ordered by Entity ID using appropriate Kafka Partition Keys.
4. **No Schema Sharing via Kafka:** Kafka message serialization must use standard Proto3 schemas. Changes must pass strict backward-compatibility checks.

### Workflow & Orchestration (Temporal) Guardrails
1. **Determinism in Workflows:** Temporal workflow code must be completely deterministic. No direct network calls, random number generation, system clock reads, or direct database access are allowed inside workflows. All side-effects must be packaged in **Temporal Activities**.
2. **Orchestration vs. Choreography:** Complex sagas spanning multiple domains must use Temporal Orchestration rather than long chains of loose Kafka events ("choreography chaos"). Simple, decoupled notifications and telemetry should remain as Kafka pub-sub events.
3. **Idempotency in Activities:** Temporal activities must be designed to be safely retried.

### Financial Correctness Guardrails
1. **Double-Entry Bookkeeping:** All ledger operations must represent a strict zero-sum double-entry schema (debits equal credits). No single-entry balance updates.
2. **Decimal Precision:** Floating-point numbers must never be used for currency. Amounts must be represented as arbitrary-precision decimals (e.g., Go `shopspring/decimal` or specialized integer representation such as minor currency units).
3. **Immutability of Ledger Logs:** Ledger tables must be insert-only. Adjustments or reversals must be represented as new balancing entries, never as standard `UPDATE` or `DELETE` operations on historical transactions.

---

## 2. The 10-Point Architecture Review Checklist

When reviewing any design document, the Architecture Office will run it against this structured 10-point checklist:

### 1. Bounded Context & DDD Boundary Verification
* *Does the design respect domain boundaries?*
* *Is there any leaking of domain models across contexts?*
* *Is the integration pattern (e.g., Anti-Corruption Layer, Open Host Service) clearly defined?*

### 2. Event-Driven & Transactional Correctness
* *Does it use the Transactional Outbox pattern for publishing events?*
* *Are consumers designed as idempotent handlers?*
* *Is there a plan for handling out-of-order Kafka events?*

### 3. Temporal Workflow Boundaries
* *Are orchestration flows clean and isolated?*
* *Are workflow boundaries correctly defined, or should a step be a simple asynchronous activity?*
* *Is the retry policy for Temporal activities configured correctly with expontential backoffs?*

### 4. Data Ownership & Storage Isolation
* *Is there a strict Database-per-Domain separation?*
* *Are there any cross-domain joins or shared tables proposed?*
* *Is the chosen PostgreSQL schema optimized for high concurrency, indexing, and indexing of UUID keys?*

### 5. Multi-Tenant, Multi-Brand, Multi-Region Routing
* *How is tenant and brand isolation achieved (e.g., logical tenant ID in DB, separate schemas, or routing headers)?*
* *Is tenant context propagated correctly through gRPC metadata and Kafka headers?*
* *Does the architecture handle multi-region active-active or active-passive setups safely (avoiding write conflicts)?*

### 6. Security, Secrets & Governance Gaps
* *Are secrets stored exclusively in HashiCorp Vault, rather than hardcoded environment variables or config files?*
* *Is there proper transport security (mTLS) for gRPC and Kafka?*
* *Is sensitive data (e.g., PII, payment info) encrypted at rest using Vault Transit engine or KMS?*

### 7. Future Scaling & High-Availability Risks
* *Does the design introduce a single point of failure (SPOF)?*
* *Are Kafka partitioning keys chosen correctly to prevent hot partition issues?*
* *Are caching strategies (Redis) clearly defined with appropriate TTLs and eviction policies to prevent stale data?*

### 8. Observability, Distributed Tracing & Auditability
* *Is OpenTelemetry context propagation configured across gRPC, HTTP, Kafka, and Temporal?*
* *Does the system log sufficient audit details for regulatory compliance?*
* *Are there structured metrics defined for Prometheus monitoring?*

### 9. Telecom OSS/BSS Alignment
* *Does the architecture integrate cleanly with telecommunication protocols and standards (e.g., TM Forum APIs, CDR processing)?*
* *How are real-time events managed (e.g., call detailed records, billing triggers, usage telemetry)?*

### 10. Go Implementation Feasibility
* *Is the design easily implementable in highly concurrent Go?*
* *Does it avoid heavy allocation patterns that could trigger Go Garbage Collector latency spikes?*
* *Are concurrency control mechanisms (channels, mutexes, context cancellation) cleanly aligned?*

---

## 3. Review Verdicts and Process Lifecycle

Each document review will conclude with one of the following official verdicts:

```mermaid
graph TD
    A[Incoming Architecture Document] --> B[Architecture Review Phase]
    B --> C{Review Verdict}
    C -->|APPROVED| D[Proceed to Detailed Design & Implementation]
    C -->|APPROVED WITH CONDITIONS| E[Proceed subject to satisfying concrete Action Items]
    C -->|NEEDS REVISION| F[Re-draft and resubmit to Arch Office]
```

### Verdict Definitions:
* **APPROVED:** The design matches the ZoikoNex architecture principles and stack perfectly. Implementation may proceed immediately.
* **APPROVED WITH CONDITIONS:** The design is structurally sound but requires specific modifications, additional guardrails, or minor design decisions resolved before development completes. These conditions are logged as Action Items in the Registry.
* **NEEDS REVISION:** The design contains a major architectural flaw, DDD boundary violation, data leak, or scaling risk. The document must be updated and resubmitted for full review.
