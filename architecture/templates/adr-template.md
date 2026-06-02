# [ADR-XXXX]: [Short, Descriptive Title of the Decision]

* **Status:** [Proposed | Accepted | Rejected | Deprecated | Superseded by [ADR-YYYY](link)]
* **Date:** [YYYY-MM-DD]
* **Authors:** [Name / Email / Role]
* **Deciders:** [Name / Role / Arch Office Approval]
* **Bounded Context / Domain:** [Specify Bounded Context(s) impacted]
* **Technical Stack Affected:** [e.g., Go, gRPC, Kafka, Temporal, Postgres, Vault]

---

## 1. Context and Problem Statement

[Describe the context, the forces at play, the customer/technical needs, or the scaling issue we are trying to resolve. Frame it clearly as a question: "How do we solve X while maintaining architectural principles Y?"]

---

## 2. Decision Drivers

* [Driver 1: e.g., Must maintain Database-per-Domain isolation]
* [Driver 2: e.g., High throughput requirement (> 10k req/sec)]
* [Driver 3: e.g., Regulatory compliance / Multi-Country tenant separation]
* [Driver 4: e.g., Ease of Go implementation and debuggability]

---

## 3. Considered Options

* **Option 1:** [Name of Option 1]
* **Option 2:** [Name of Option 2]
* **Option 3:** [Name of Option 3]

---

## 4. Decision Outcome

Chosen Option: **[Option X]**, because [provide succinct explanation of why this option was chosen, highlighting how it balances the decision drivers better than the alternatives].

### Consequences & Impact

* **Positive Impacts (Benefits):**
  * [Benefit 1: e.g., Simplifies data ownership boundary]
  * [Benefit 2: e.g., Leverages built-in Go concurrency safety]
* **Negative Impacts (Risks / Trade-offs):**
  * [Risk 1: e.g., Introduces network overhead due to separate gRPC hop]
  * [Risk 2: e.g., Requires custom caching logic in Redis]
* **Migration / Transition Strategy:**
  * [Describe how existing code or databases will migrate to this new pattern]

---

## 5. Architectural Principle Alignment Checklist

Verify how this decision aligns with the foundational ZoikoNex architecture principles:

| Principle | Alignment Method / Verification |
| :--- | :--- |
| **Domain-Driven Design** | [How it respects bounded contexts and aggregate roots] |
| **Event-Driven Architecture** | [Kafka event flow, replay-safety, and schemas] |
| **Database Isolation** | [Confirmed no shared databases or cross-DB queries] |
| **Transactional Correctness** | [Details on Outbox pattern and Idempotent consumers] |
| **Multi-Tenant / Isolation** | [Data partitioning and separation strategy] |
| **Security & Secrets** | [Use of HashiCorp Vault, role-based access control, encryption] |
| **Go & Distributed Systems** | [Go concurrency-safety, OpenTelemetry tracing coverage] |

---

## 6. Pros and Cons of the Options

### [Option 1]

[Detailed description of Option 1]

* **Pro:** [Argument 1]
* **Pro:** [Argument 2]
* **Con:** [Counterargument 1]
* **Con:** [Counterargument 2]

### [Option 2]

[Detailed description of Option 2]

* **Pro:** [Argument 1]
* **Pro:** [Argument 2]
* **Con:** [Counterargument 1]
* **Con:** [Counterargument 2]

---

## 7. References & Stakeholder Sign-Off

* [Link 1: Issue tracker, epic link, or slack conversation]
* [Link 2: Reference documentation or external research]
* **Arch Office Representative Signature:** `[Representative Name / Date]`
