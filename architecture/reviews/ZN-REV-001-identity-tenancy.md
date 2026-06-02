# [ZN-REV-001]: Identity & Tenancy Service Architecture Review

* **Date of Review:** 2026-06-02
* **Document Reviewed:** [Identity & Tenancy Service Architecture Blueprint](file:///d:/Internships/Zoiko/ZoikoNex/architecture/domains/identity-tenancy-architecture.md)
* **Domain / Bounded Context:** Identity & Tenancy
* **Lead Architect:** ZoikoNex Architecture Office (Principal Architect)
* **Review Verdict:** **APPROVED** (All mandatory conditions satisfied in revised blueprint dated 2026-06-02)

---

## 1. Architectural Evaluation & Analysis

As the Principal Architect, I have evaluated the proposed **Identity & Tenancy** design against the 10-point checklist. Below is the in-depth structural analysis of the core components.

### A. DDD Bounded Contexts & Aggregate Boundaries
* **Bounded Contexts Evaluation:** The logical division into *Tenancy*, *Identity & Auth*, and *Authorization* contexts is conceptually clean. However, housing them in a single physical microservice sharing a single database invites **Context Bleeding**. Developers might bypass gRPC hops and execute direct database queries across context tables, violating core DDD isolation principles.
* **Aggregate Boundaries Evaluation:**
  * **The Identity Aggregate Issue:** Combining physical `User` and machine `ServiceAccount` into a single aggregate is a **structural risk**. Service accounts have distinct lifecycles (API keys, client-credentials flows, non-expiring tokens, lack of MFA/passwords) compared to physical users (MFA, password history, OIDC federated login). Combining them introduces unnecessary null fields and business logic branching.
  * **Credential Leakage Risk:** Housing credentials (`PasswordHash`, `MFASecret`) as direct entities within the `Identity` aggregate root increases memory exposure. Loading a user profile for a non-auth flow will unnecessarily pull cryptographic secrets into active RAM.

### B. Authorization Model: RBAC, PBAC & Future ABAC Readiness
* **Flexibility & Completeness:** The database-driven design perfectly solves the hardcoding anti-pattern. Mapped policy rules completely dissociate authorizations from hardcoded configurations.
* **ABAC Extensibility:** The integration of a `ConditionJSON` field on the `AccessPolicy` aggregate represents a highly elegant and extensible design. By representing condition structures as boolean logic trees, the engine can easily transition to full Attribute-Based Access Control (ABAC) without database changes.
* **Missing Policy Compilations:** Evaluating parsed JSON trees on every single authorization check introduces severe CPU cycles and latency overhead.

### C. Multi-Tenant & Multi-Brand Isolation
* **Isolation Mapping:** Enforcing tenant isolation at the boundary using a gRPC/HTTP interceptor and propagating it down to database adapters is standard. 
* **Data Contamination Risk:** A single SQL filtering mistake by a developer could result in multi-tenant data leakage. Logical partitioning (simple `tenant_id` column filters) is insufficient for high-security enterprise brands.
* **Multi-Brand Model:** Treating `Brand` as an entity inside the `Tenant` aggregate is structurally correct.

### D. Service Account & Session Management Design
* **Session Aggregate Boundary:** The `Session` aggregate correctly tracks device fingerprints and refresh token hashes for physical users.
* **Service Account Token Strategy:** The session model does not explicitly detail how Service Account tokens are managed. If service accounts use static API tokens, passing them through the `Session` aggregate (designed for ephemeral user sessions) violates the aggregate's conceptual model.

---

## 2. 10-Point Checklist Evaluation

🟢 **Pass** | 🟡 **Conditional** | 🔴 **Blocked** | ⚪ **N/A**

### 1. Bounded Context & DDD Boundary Verification — 🟡 **Conditional**
* **Findings:** Logical context boundaries are clear, but physical boundaries are vulnerable due to shared PostgreSQL storage. Explicit package-level boundary rules must prevent cross-context imports.

### 2. Event-Driven & Transactional Correctness — 🟢 **Pass**
* **Findings:** Leverages transactional outbox and idempotent consumers correctly. Event payloads are thin-event or payload-complete where appropriate.

### 3. Temporal Workflow Boundaries — 🟢 **Pass**
* **Findings:** The use of `TenantProvisionedSaga` via Temporal correctly orchestrates multi-service actions during new tenant setups, avoiding raw event choreography chaos.

### 4. Data Ownership & Storage Isolation — 🟡 **Conditional**
* **Findings:** Strict DB-per-domain is met. However, within the domain DB, we must enforce separation of schemas for different contexts (e.g. `identity` schema, `tenancy` schema, `auth` schema) to prevent cross-context joins.

### 5. Multi-Tenant, Multi-Brand, Multi-Region Routing — 🟡 **Conditional**
* **Findings:** Logical routing is well designed. However, we must provide physical schema-level separation (multi-schema inside a single DB cluster) as a configurable option for ultra-high-security brands.

### 6. Security, Secrets & Governance Gaps — 🔴 **Blocked**
* **Findings:** 
  1. No mechanism is defined for **JWT revocation** (token blocklisting) in case of compromised user sessions.
  2. Cryptographic credentials are loaded in-memory within the generic `Identity` aggregate.
  3. Lack of **Bring Your Own Key (BYOK)** support for multi-tenant data encryption-at-rest.

### 7. Future Scaling & High-Availability Risks — 🟡 **Conditional**
* **Findings:** Evaluating complex JSON conditions dynamically during every request will cause latency degradation. High-throughput demands require pre-compiled policy evaluation caching in Redis.

### 8. Observability, Distributed Tracing & Auditability — 🟢 **Pass**
* **Findings:** OpenTelemetry context propagation across boundaries is properly aligned.

### 9. Telecom OSS/BSS Alignment — ⚪ **N/A**
* **Findings:** No direct telecom protocols intersect this foundational security service, though downstream billing context integration remains a clean consumer.

### 10. Go Implementation Feasibility — 🟢 **Pass**
* **Findings:** Package structures align well with standard Go concurrency safety and Go clean architecture layout.

---

## 3. Structural Gaps & Architectural Recommendations

### A. Missing Bounded Contexts
1. **Audit & Regulatory Compliance Context:** 
   * *Gap:* Storing compliance audits (who accessed what, when, and who upgraded what policy) inside normal application databases violates audit immutability.
   * *Recommendation:* Separate security auditing into an isolated bounded context, sending events directly to a write-once ledger-style Postgres database.
2. **Federated Credentials & Identity Provider (IdP) Context:**
   * *Gap:* Mixing external federated identity maps (OIDC, SAML, OAuth connections) within the internal identity struct creates structural pollution.

### B. Missing Aggregates
1. **`Credential` Aggregate (Separated from Identity):**
   * *Gap:* Cryptographic credentials should never reside inside the standard User/Identity aggregate root.
   * *Recommendation:* Separate credentials into an independent `Credential` aggregate that is *only* queried during authentication flows.
2. **`APIKey` / `ClientCredential` Aggregate (Separated from Session):**
   * *Gap:* Machine-to-machine integrations (Service Accounts) use static API tokens with distinct security policies that should not reside in the ephemeral user `Session` aggregate.
3. **`PolicyVersion` Aggregate:**
   * *Gap:* Dynamic policy changes require an audit trail and rollback capabilities.

### C. Missing Governance Concerns
1. **GDPR / Privacy Governance:**
   * *Gap:* No explicit strategy is defined for physical user "Right to be Forgotten" (data purging vs. anonymization) while preserving transaction logs for financial audits.
2. **Policy Drift & Integrity Verification:**
   * *Gap:* In a fully database-driven authorization model, an attacker gaining write access to the policy tables could grant themselves system-wide access without code changes.
   * *Recommendation:* Enforce cryptographic signing of database-driven policies. The evaluator must verify the signature using a public key held securely in Vault before executing.

### D. Missing Security Concerns
1. **Stateless Token Revocation (JWT Blocklisting):**
   * *Gap:* A compromised JWT cannot be invalidated instantly without a distributed blocklist.
   * *Recommendation:* Maintain a Redis-backed bloom filter of revoked token signatures with a TTL matching the token expiration window.
2. **MFA Step-Up Authentication:**
   * *Gap:* No architecture defined for high-value resource protection (e.g. approving a $100k telecom order) requiring a real-time step-up MFA challenge.

### E. Missing Scalability Concerns
1. **Evaluation Engine Latency Mitigation:**
   * *Recommendation:* Implement a **Dynamic Rule Compiler**. On service start and during policy update events, policies must be compiled into Go memory-based evaluation logic and cached.
2. **Database Connection Exhaustion:**
   * *Recommendation:* Specify **PgBouncer** in session-pooling mode for all Postgres instances.

---

## 4. Required Action Items & Verdict Conditions

To transition the Identity & Tenancy architecture to full approval, the following modifications must be incorporated into the blueprint:

### Mandatory Blocker Fixes (Required for Full Approval)
1. **Isolate Cryptographic Credentials:** Modify the aggregate design to isolate passwords, tokens, and MFA keys into a dedicated `Credential` aggregate, distinct from `Identity`.
2. **Design a JWT Revocation Architecture:** Detail the Redis-backed bloom filter or token blocklisting flow to handle immediate user suspension and logouts.
3. **Establish Policy Cryptographic Signing:** Add a governance rule requiring dynamic database policies to be digitally signed to prevent database tampering vulnerabilities.
4. **Separate Service Account API Keys:** Formulate a distinct Aggregate and lifecycle management strategy for machine-to-machine API keys, completely decoupled from user sessions.

### Operational Conditions (To be addressed during Detailed Design)
1. **Context Schema Separation:** Detail the mapping of individual PostgreSQL schemas (`tenancy`, `auth`, `identity`) inside the single domain database.
2. **Policy Evaluation Caching:** Detail the Redis key structure and TTL invalidation triggers for compiled policy rules.
