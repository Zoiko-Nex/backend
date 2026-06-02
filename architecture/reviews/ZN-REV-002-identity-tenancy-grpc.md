# [ZN-REV-002]: Identity & Tenancy gRPC Contract Specification Review

* **Date of Review:** 2026-06-02
* **Document Reviewed:** [gRPC Contract Specification Plan](file:///C:/Users/Ayush/.gemini/antigravity-ide/brain/e6491b22-95e2-469f-86e1-5fa1e9d26178/implementation_plan.md)
* **Domain / Bounded Context:** Identity & Tenancy
* **Lead Architect:** ZoikoNex Architecture Office (Principal Architect)
* **Review Verdict:** **APPROVED** (All mandatory conditions satisfied in revised contract specification dated 2026-06-02)

---

## 1. Architectural Boundary & Domain Alignment Evaluations

As the Principal Architect, I have evaluated the proposed gRPC contract plan. Below is the strategic domain boundary and security evaluation.

### A. Session Boundary Correctness (User vs. Session Isolation)
* **Evaluation:** Mapping ephemeral Session operations inside a general `UserService` is a **critical boundary error**. 
* **Rationale:** Physical Users and Session states have fundamentally different scale and lifecycle profiles. User profiles are stored in PostgreSQL with infrequent writes ($O(10/sec)$). Sessions are high-velocity, ephemeral states stored in Redis with extremely high write/eviction rates ($O(10k/sec)$ during peak traffic). Housing session lifecycle management (login, refresh, logout, token verification) inside the `UserService` creates database connection contention and violates the Single Responsibility Principle.
* **Verdict:** Sessions must be isolated into a dedicated **`SessionService`** boundary.

### B. Authorization Boundaries (Administration vs. Real-Time Evaluation)
* **Evaluation:** Combining access policy administration (creating roles, editing dynamic rules) and access checks (evaluating permissions on every API request) in a single service is a **scalability and security risk**.
* **Rationale:** Access check evaluations (`CheckAccess`) operate in the primary request path of *every* microservice API call on the platform. They must achieve sub-millisecond latency SLAs and scale horizontally. Policy administration occurs infrequently and requires strict write-level auditing. 
* **Verdict:** We must decouple this boundary into:
  1. **`AuthorizationAdminService`:** Exposes administrative write operations (creating roles, mapping policies, managing group memberships).
  2. **`AccessEvaluatorService`:** A high-performance, read-only query service dedicated solely to dynamic permission evaluation checks (`CheckAccess`, `BatchCheckAccess`). This allows separate deployment scaling, network isolation, and read-replica database routing rules.

### C. AuditTrailService Constraints (Write Exclusions)
* **Evaluation:** The proposal correctly identifies `AuditTrailService` as a query pipeline. I must reinforce that it must remain **strictly Query-Only**.
* **Rationale:** All platform audits must be recorded asynchronously via Debezium CDC and Kafka event consumption. If other services are allowed to execute write RPCs (e.g. `LogAudit`) directly against this service, it creates a synchronous network bottleneck, violates transactional outbox isolation, and introduces audit forgery risks.
* **Verdict:** The gRPC service contract must expose zero write methods.

### D. Credential Service Boundary Exposure
* **Evaluation:** Housing credentials management (password modification, MFA registration, recovery key management) inside the standard `UserService` represents a **severe security exposure vector**.
* **Rationale:** Administrative gateways managing general user profiles should not have access to methods handling raw credential mutation.
* **Verdict:** Credential operations must be completely isolated in a dedicated, highly protected **`CredentialService`**. Access to this service at the gRPC layer must require step-up authentication validation.

---

## 2. Identified Gaps & Missing Architectural Mappings

To ensure the Identity & Tenancy gRPC contracts are robust, the following missing specifications must be addressed:

### A. Missing Bounded Context Services
1. **`TenantConfigurationService`:**
   * *Gap:* Separating tenant custom branding configs (SSO mappings, custom SMTP parameters, theme styling URLs) from primary tenant provisioning (`TenancyService`). Provisioning represents a slow-frequency system action, whereas configuration is dynamically read by gateways.
2. **`OIDCDiscoveryService`:**
   * *Gap:* A dedicated service boundary to expose public standards metadata (OIDC configuration, dynamic JSON Web Key Sets (JWKS) lookups) for external partner integrations.

### B. Missing RPC Categories & Methods
1. **`BatchCheckAccess` (AccessEvaluatorService):**
   * *Gap:* Frontends and API Gateways rendering complex UI layouts must check multiple distinct permissions simultaneously. Individual `CheckAccess` loops add network latency. A batch check is mandatory.
2. **`ImpersonateUser` (SessionService):**
   * *Gap:* Customer support administrators need time-bound, audited, and strictly restricted access to mimic tenant users for diagnostics.

### C. Missing Governance & Security Concerns
1. **API Rate Limiting Interceptors:**
   * *Gap:* Public and external partner gateways consuming Identity gRPC services can starve backend resources under heavy concurrent loops.
   * *Recommendation:* Enforce strict, metadata-driven rate limiting limits using token bucket algorithms in Redis.
2. **MFA Step-Up Challenge Interceptor:**
   * *Gap:* Dynamic policy rules might specify that highly sensitive operations (e.g., modifying access policies) require the caller to verify their MFA token dynamically. The gRPC interceptor must support throwing specialized `STEP_UP_REQUIRED` metadata errors.

### D. Missing Observability & Tracing Requirements
1. **OpenTelemetry Baggage Context Propagation:**
   * *Gap:* Distributed traces must pass tenant and brand context automatically down the service chain.
   * *Recommendation:* The gRPC interceptors must inject `tenant_id` and `brand_id` into the **OpenTelemetry Baggage** context. Downstream PostgreSQL database tracers (e.g., pg_stat_statements) and logging nodes can then extract and index telemetry automatically by Tenant ID.

---

## 3. Required Action Items & Verdict Conditions

The following architectural updates are required before generating the final gRPC Contract Specification document:

### Mandatory Blocker Fixes (Required for Full Approval)
1. **Establish 7 Core gRPC Services:** Reconstruct the service namespace boundaries to define exactly:
   * `TenancyService` (Tenant/Brand provisioning lifecycle)
   * `TenantConfigurationService` (Dynamic customization settings)
   * `UserService` (Human profile actions)
   * `SessionService` (Ephemeral logins, tokens, logouts, user impersonations)
   * `CredentialService` (MFA secrets, password rotations, recovery keys)
   * `AuthorizationAdminService` (Policies, Roles, Groups creation)
   * `AccessEvaluatorService` (High-performance `CheckAccess`, `BatchCheckAccess` evaluations)
2. **Standardize Query-Only Audit Service:** Confirm `AuditTrailService` exposes zero write methods.
3. **Map gRPC Metadata Interceptors:** Define structural requirements for interceptors managing:
   * Multi-Tenant context binding (`x-tenant-id`)
   * W3C distributed tracing propagation (`traceparent`)
   * OpenTelemetry Baggage context propagation
   * Client-supplied rate limit checking and idempotency mapping
