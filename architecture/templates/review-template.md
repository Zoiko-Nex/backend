# [ARCH-REV-XXXX]: [Review of Document Title]

* **Date of Review:** [YYYY-MM-DD]
* **Document Reviewed:** [Name/Version of the Source Architecture Doc]
* **Domain / Bounded Context:** [e.g., Billing, Customer Management, Network OSS]
* **Lead Architect:** ZoikoNex Architecture Office
* **Review Verdict:** **[PENDING | APPROVED | APPROVED WITH CONDITIONS | NEEDS REVISION]**

---

## 1. Executive Summary & Design Overview

[Provide a high-level summary of the proposed architecture, its business objectives, and its core structural design.]

---

## 2. Interface & System Boundary Mapping

Detail how this bounded context communicates with the rest of the ZoikoNex platform.

### A. Synchronous APIs (gRPC & HTTP/REST)
* **Exposed gRPC Services:**
  * `rpc MethodName(RequestType) returns (ResponseType);` — *Purpose and auth*
* **Consumed gRPC Services:**
  * `rpc DownstreamMethod(...)` — *Bounded context called*
* **External HTTP/REST Gateway Endpoints:**
  * `METHOD /api/v1/path` — *Purpose*

### B. Asynchronous Messaging (Kafka Topics)
* **Published Events:**
  * `TopicName` — *Schema reference, partition key choice, transactional outbox method*
* **Consumed Events:**
  * `TopicName` — *Schema reference, consumer group, idempotency strategy*

### C. Workflow Orchestration (Temporal)
* **Workflow Definition:**
  * `WorkflowName` — *Details on state machine triggers, timeouts, queries, and signals*
* **Activities:**
  * `ActivityName` — *Responsibility, target database operations, retry limits*

---

## 3. 10-Point Checklist Evaluation

This section evaluates the design against the ZoikoNex 10-point checklist. Each item must be graded as:
🟢 **Pass** (Complies fully) | 🟡 **Conditional** (Minor change required) | 🔴 **Blocked** (Critical violation) | ⚪ **N/A** (Not applicable)

### 1. Bounded Context & DDD Boundary Verification — [Grade]
* **Findings:** [Analyze context mapping, aggregate roots, ID references, and models boundary leakage]

### 2. Event-Driven & Transactional Correctness — [Grade]
* **Findings:** [Analyze transactional outbox implementation, consumer idempotency, event payloads, and retry strategies]

### 3. Temporal Workflow Boundaries — [Grade]
* **Findings:** [Verify deterministic workflows, orchestrator vs. choregraphy design, activity isolation, and retries]

### 4. Data Ownership & Storage Isolation — [Grade]
* **Findings:** [Verify Database-per-Domain separation, absence of cross-DB joins, PostgreSQL schema soundness, index optimization, and UUID primary keys]

### 5. Multi-Tenant, Multi-Brand, Multi-Region Routing — [Grade]
* **Findings:** [Verify separation logic, context propagation through gRPC/Kafka headers, and write conflict strategies for multi-region]

### 6. Security, Secrets & Governance Gaps — [Grade]
* **Findings:** [Verify Vault integration, mTLS configuration, encryption-at-rest of PII, and role-based access controls]

### 7. Future Scaling & High-Availability Risks — [Grade]
* **Findings:** [Evaluate single points of failure, hot Kafka partitions, Redis caching/eviction policies, and database connection pooling/sharding potential]

### 8. Observability, Distributed Tracing & Auditability — [Grade]
* **Findings:** [Verify OpenTelemetry context propagation, tracing coverage, Prometheus metrics definition, and structured audit logs]

### 9. Telecom OSS/BSS Alignment — [Grade]
* **Findings:** [Verify alignment with TM Forum guidelines, CDR processing pipeline, and real-time charging/billing event processing if applicable]

### 10. Go Implementation Feasibility — [Grade]
* **Findings:** [Check Go specific concurrency-safety, memory allocation performance risks, goroutine leakage vectors, and code organization]

---

## 4. Key Architectural Risks & Future Scaling Impacts

[Provide in-depth analysis of scaling limits, performance degradation points, network hops, DB connection counts under high load, and future-proofing considerations.]

---

## 5. Missing Architectural Decisions & Ambiguities

[Highlight sections of the provided document where decisions are missing, ambiguous, or incomplete. E.g., "The document does not state how billing reversals are handled," or "The database sharding key is not specified."]

---

## 6. Action Items & Verdict Conditions

List the mandatory and optional changes required of the design team based on this review.

### Mandatory Blocker Fixes (Required for Approval / Needs Revision)
1. **[Blocker 1]** - *Reference Checklist Item* - [Detailed fix required]
2. **[Blocker 2]** - *Reference Checklist Item* - [Detailed fix required]

### Operational Conditions (For Approved with Conditions)
1. **[Condition 1]** - *Reference Checklist Item* - [Detailed work/mitigation required]
2. **[Condition 2]** - *Reference Checklist Item* - [Detailed work/mitigation required]

### Architectural Recommendations (Optional / Best Practices)
1. **[Recommendation 1]** - [Standard enhancement]
