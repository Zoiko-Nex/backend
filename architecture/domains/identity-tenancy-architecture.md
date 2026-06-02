# ZoikoNex Identity & Tenancy Service Architecture Blueprint

This document defines the reconstructed microservice architecture, domain boundaries, aggregate design, and package structure for the **ZoikoNex Identity & Tenancy Service**. This blueprint incorporates all mandatory findings and structural changes required under the architectural review **ZN-REV-001**.

---

## 1. Domain Ownership Model & Bounded Contexts

The Identity & Tenancy domain is divided into six logical, highly decoupled Bounded Contexts. While operating within a single physical microservice boundary to maintain deployment simplicity, boundaries are strictly enforced at the database schema and logical code package levels to prevent context bleeding.

```mermaid
graph TD
    subgraph "Identity & Tenancy Microservice Boundary"
        A[Tenancy Context]
        B[Human Identity Context]
        C[Machine Identity Context]
        D[Credential Context]
        E[Authorization Context]
        F[Audit Context]
    end
    
    A -->|Propagates Isolation Context| B
    A -->|Propagates Isolation Context| C
    B -->|Requires Auth Challenges| D
    B -->|Resolves Identity context| E
    C -->|Resolves Identity context| E
    
    B -.->|Asynchronous Events| F
    C -.->|Asynchronous Events| F
    E -.->|Asynchronous Events| F
```

### Bounded Context Specifications:

1. **Tenancy Context:**
   * **Responsibility:** Manages the lifecycle, subscription levels, configuration mappings, and routing metrics for Tenants and Brands.
   * **Isolation Constraint:** Dictates downstream isolation metadata. All inbound system requests must resolve Tenant and Brand headers through this context.

2. **Human Identity Context:**
   * **Responsibility:** Manages physical human users, profiles, account suspension statuses, contact info, and registration workflows. Decoupled from credentials.

3. **Machine Identity Context:**
   * **Responsibility:** Manages non-interactive service accounts used by automated services, external API integrations, or background workers. Decoupled from human user lifecycles.

4. **Credential Context (Cryptographic Boundary):**
   * **Responsibility:** Isolated security container managing authentication secrets. Interacts directly with hashing, encryption-at-rest keys, and multifactor challenges. Decoupled from profiles to prevent memory exposure.

5. **Authorization Context:**
   * **Responsibility:** Evaluates platform permissions dynamically. Fully database-driven, managing dynamic RBAC, PBAC (Policy-Based Access Control), and providing attributes mapping for ABAC (Attribute-Based Access Control).

6. **Audit Context:**
   * **Responsibility:** Immutability-backed security and operational log ledger. Asynchronously consumes core domain events via Apache Kafka to guarantee non-repudiation and auditability.

---

## 2. Reconstructed Service Package Layout

The service enforces strict package boundaries to ensure that clean architecture layer rules are maintained and logical contexts do not bleed.

```
services/identity-tenancy/
├── cmd/server/                     # App bootstrap and Vault credential loaders
├── migrations/                     # Schema-separated SQL migrations (schemas: tenancy, identity, credential, auth, audit)
├── internal/
│   ├── domain/                     # Core aggregates, business boundaries (Zero external dependencies)
│   │   ├── tenant/                 # Tenant & Brand child entities
│   │   ├── user/                   # Human User aggregate root
│   │   ├── serviceaccount/         # ServiceAccount, APIKey, ClientCredential aggregates
│   │   ├── credential/             # Cryptographic Credential aggregate root
│   │   ├── authorization/          # Role, Permission, AccessPolicy, Group aggregates
│   │   ├── session/                # JWT metadata & ephemeral User session aggregates
│   │   └── audit/                  # AuditTrail aggregate (immutable log schema)
│   ├── usecase/                    # Orchestrates cross-aggregate transactions
│   │   ├── tenant/
│   │   ├── user/
│   │   ├── serviceaccount/
│   │   ├── credential/             # Interactive authenticator matching use cases
│   │   ├── authorization/          # Dynamic policy verification & compiled engine execution
│   │   └── audit/                  # Audit record creation use cases
│   ├── repository/                 # Secondary adapters (PostgreSQL schemas, Redis cache engines)
│   │   ├── postgres/
│   │   │   ├── tenant_store.go
│   │   │   ├── user_store.go
│   │   │   ├── credential_store.go
│   │   │   └── ...
│   │   └── redis/                  # Session tracking and dynamic policy Radix tree caching
│   └── delivery/                   # Interface delivery layers
│       ├── grpc/                   # Internal microservice communication APIs
│       ├── http/                   # External OIDC/OAuth2 endpoints & REST APIs
│       ├── kafka/                  # Kafka event publishers & asynchronous consumers
│       └── temporal/               # Complex sagas (e.g. TenantProvisionedSaga)
```

---

## 3. Aggregate Design & Decoupled Boundaries

Inter-aggregate modifications target Aggregate Roots only. All cross-aggregate references must be by **ID only**.

```
+-----------------------------------------------------------------------------------+
| Tenant Aggregate Root [Tenancy Context]                                           |
|   - ID (UUID)                                                                     |
|   - Name (String)                                                                 |
|   - DomainSuffix (String)                                                         |
|   - Status (Enum: Active, Suspended)                                              |
|   + Brands (List of Entities - Logical child entity representation)               |
|       - ID (UUID)                                                                 |
|       - Name (String)                                                             |
|       - CodeName (String)                                                         |
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| User Aggregate Root [Human Identity Context]                                      |
|   - ID (UUID)                                                                     |
|   - TenantID (UUID)                                                               |
|   - BrandID (UUID)                                                                |
|   - Email (String)                                                                |
|   - FullName (String)                                                             |
|   - Status (Enum: Registered, Active, Suspended)                                  |
|   - CredentialID (UUID)  --> Direct ID Reference to Credential Aggregate           |
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| ServiceAccount Aggregate Root [Machine Identity Context]                          |
|   - ID (UUID)                                                                     |
|   - TenantID (UUID)                                                               |
|   - BrandID (UUID)                                                                |
|   - TechnicalName (String)                                                        |
|   - Description (String)                                                          |
|   - Status (Enum: Active, Suspended)                                              |
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| Credential Aggregate Root [Credential Context]                                    |
|   - ID (UUID)                                                                     |
|   - IdentityID (UUID) --> Maps to User Aggregate ID                               |
|   - PasswordHash (String)                                                         |
|   - MFASecret (String)                                                            |
|   + PasswordHistory (List of Value Objects)                                       |
|       - PasswordHash (String)                                                     |
|       - SetAt (Time)                                                              |
|   + RecoveryCodes (List of Value Objects)                                         |
|       - CodeHash (String)                                                         |
|       - Used (Boolean)                                                            |
|   + WebAuthnCredentials (List of Entities)                                        |
|       - CredentialID (String)                                                     |
|       - PublicKey (String)                                                        |
|       - Counter (Uint32)                                                          |
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| APIKey Aggregate Root [Machine Identity Context]                                  |
|   - ID (UUID)                                                                     |
|   - ServiceAccountID (UUID)                                                       |
|   - TokenPrefix (String)                                                          |
|   - TokenHash (String)                                                            |
|   - ExpiresAt (Time)                                                              |
|   - Status (Enum: Active, Revoked)                                                |
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| ClientCredential Aggregate Root [Machine Identity Context]                        |
|   - ID (UUID)                                                                     |
|   - ServiceAccountID (UUID)                                                       |
|   - ClientID (String)                                                             |
|   - ClientSecretHash (String)                                                     |
|   - RedirectURIs (List of Strings)                                                |
|   - AllowedScopes (List of Strings)                                               |
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| Role Aggregate Root [Authorization Context]                                       |
|   - ID (UUID)                                                                     |
|   - TenantID (UUID)                                                               |
|   - Name (String: unique within Tenant)                                           |
|   - Description (String)                                                          |
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| Permission Aggregate Root [Authorization Context]                                 |
|   - ID (UUID)                                                                     |
|   - Name (String)                                                                 |
|   - Action (String: e.g., "telecom:cdr:read")                                     |
|   - ResourcePattern (String: e.g., "urn:zoikonex:billing:*")                      |
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| AccessPolicy Aggregate Root [Authorization Context]                               |
|   - ID (UUID)                                                                     |
|   - TenantID (UUID)                                                               |
|   - Name (String)                                                                 |
|   - SubjectType (Enum: User, ServiceAccount, Group)                               |
|   - SubjectID (UUID)                                                              |
|   + Rules (List of Value Objects)                                                 |
|       - Effect (Enum: Allow, Deny)                                                |
|       - ActionPattern (String)                                                    |
|       - ResourcePattern (String)                                                  |
|       - ConditionJSON (String)                                                    |
|   - PolicySignature (String) --> Dynamic cryptographic signature loaded from Vault|
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| Group Aggregate Root [Authorization Context]                                      |
|   - ID (UUID)                                                                     |
|   - TenantID (UUID)                                                               |
|   - Name (String)                                                                 |
|   - MemberIDs (Set of UUIDs)                                                      |
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| Session Aggregate Root [Session Context]                                          |
|   - ID (UUID)                                                                     |
|   - UserID (UUID) --> Refers exclusively to Human User Aggregate ID               |
|   - RefreshTokenHash (String)                                                     |
|   - DeviceFingerprint (String)                                                    |
|   - ExpiresAt (Time)                                                              |
+-----------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------+
| AuditTrail Aggregate Root [Audit Context]                                         |
|   - ID (UUID)                                                                     |
|   - TenantID (UUID)                                                               |
|   - EventType (String: e.g., "auth.login.success", "auth.mfa.updated")            |
|   - ActorID (UUID)                                                                |
|   - ActorType (Enum: User, ServiceAccount, System)                                |
|   - ClientIP (String)                                                             |
|   - UserAgent (String)                                                            |
|   - PayloadJSON (String)                                                          |
|   - Timestamp (Time)                                                              |
+-----------------------------------------------------------------------------------+
```

---

## 4. Dynamic Authorization Engine (PBAC & ABAC Alignment)

The dynamic evaluation flow matches Subject parameters against dynamic AccessPolicy rules. Hardcoding is avoided by running evaluation engines in Go.

```go
type Subject struct {
    ID          string
    TenantID    string
    BrandID     string
    Attributes  map[string]string
    Roles       []string
}

type Resource struct {
    URN         string
    Attributes  map[string]string
}

type EvaluationContext struct {
    Subject     Subject
    Resource    Resource
    Action      string
    Environment map[string]string
}
```

Dynamic policies are evaluated using a strict **Deny-First** paradigm. If any matching Deny rule is triggered, the evaluation aborts immediately. Otherwise, matching Allow rules are evaluated.

---

## 5. Delegated Administration Specification

To support multi-tiered operations without hardcoded user scopes, administrative capabilities are mapped dynamically to four strategic roles defined in the database:

### 1. Platform Owner (Global Super-Admin)
* **Scope:** System-wide (`TenantID = "*"`).
* **Managed Entities:** Creation and offboarding of Tenants, global policy structures, support admin provisioning, platform system overrides, and multi-region database sharding maps.

### 2. Tenant Admin
* **Scope:** Bound strictly to a single `TenantID` context.
* **Managed Entities:** Onboarding of human Users and Service Accounts inside their tenant, Brand configuration entity updates, Tenant-specific Role creation, Tenant-level Group mappings, and local billing profiles.

### 3. Brand Admin
* **Scope:** Bound to a specific `TenantID` and `BrandID`.
* **Managed Entities:** User provisioning restricted to their brand, custom branding templates (custom CSS overrides, SMTP settings, SSO integration parameters), and brand operational configurations.

### 4. Support Admin
* **Scope:** Temporary, audit-logged administrative permissions across Tenant boundaries.
* **Managed Entities:** Read-only diagnostics or specific restricted write access (e.g. system debugging, CDR validation) activated via temporary token grants holding strict expiration TTLs.

*All privileges are assigned via dynamic `AccessPolicy` records created in the authorization schema. Evaluators check these records dynamically against the request's context, preserving the database-driven model.*

---

## 6. Audit & Compliance Bounded Context

The Audit Context serves as the non-repudiation engine of the platform.

### Kafka-Driven Log Consumption
To ensure audit logging does not degrade primary transaction speeds, audit trail generation is completely asynchronous:

```mermaid
graph LR
    A[Domain Aggregate Actions] -->|Outbox Pattern| B[Postgres Outbox Table]
    B -->|Debezium / Outbox Processor| C[Kafka Topic: identity.security.events]
    C --> D[Audit Context Consumer]
    D -->|Validate Signature & Write| E[(Immutable SQL Database table: audit_trail)]
```

### Monitored Events:
* `auth.login.success` / `auth.login.failure`
* `auth.session.revoked`
* `auth.mfa.updated` / `auth.credentials.rotated`
* `authorization.policy.created` / `authorization.policy.updated`
* `authorization.role.assigned` / `authorization.role.revoked`
* `tenancy.tenant.provisioned` / `tenancy.tenant.suspended`

*Security Policy:* Audit logs are insert-only. PostgreSQL roles prevent `UPDATE` or `DELETE` executions on tables mapped to the `AuditTrail` aggregate.

---

## 7. Brand Ownership Evaluation & Rationale

We evaluated whether `Brand` should remain a Tenant Entity or split into a first-class independent Bounded Context.

### Evaluation Summary Table:

| Architecture Option | Pros | Cons | Verdict |
| :--- | :--- | :--- | :--- |
| **Option A: Brand as Tenant Entity** (Child Entity inside Tenant Aggregate Root) | - Zero network latency for tenant-brand queries.<br>- Simpler routing maps.<br>- Strong transactional consistency on Tenant updates. | - Tenant aggregate class grows larger.<br>- Custom branding assets metadata bloating. | **RECOMMENDED** |
| **Option B: Brand as Bounded Context** (Separate microservice or isolated aggregate root) | - Decoupled development.<br>- Brand configuration properties have distinct lifecycle. | - Requires expensive cross-domain queries or gRPC calls for basic request routing.<br>- Complex dual context propagation headers. | *Rejected* |

### Architect's Rationale & Recommendation:
Keep **Brand** within the **Tenancy Bounded Context** as an Entity logically grouped under the `Tenant` Aggregate Root. 

*Rationale:* In a multi-tenant, multi-brand platform, **Brand** is conceptually a child categorization of a Tenant. Separating it into an independent microservice creates critical physical dependencies. Every inbound HTTP request requires both Tenant and Brand validation to select correct database routing headers. A separate Bounded Context would add gRPC latency to every API call. 

*Future Mitigation Strategy:* To prevent the `Tenant` aggregate from bloating, represent the core Brand structural metadata (ID, TenantID, CodeName) within the Tenant aggregate root for routing decisions, but store detailed brand configurations (SSO configurations, SMTP integrations, styling variables) within a separate downstream context (`BrandConfiguration` domain) that consumes `BrandCreated` events.

---

## 8. JWT Revocation Architecture Options

Because JWTs are stateless, we evaluated four architecture options for instant session revocation:

### Options Evaluation:

1. **Token Versioning:**
   * *Mechanism:* Subject profiles hold a `TokenVersion`. Tokens contain this version. The API gateway checks the database/cache for the user's active version.
   * *Impact:* High database/cache load for every single API request.
2. **Database Session Store:**
   * *Mechanism:* Treat JWTs as session keys; look up active sessions in Postgres on every API call.
   * *Impact:* Destroys stateless performance gains of JWTs. Extremely high DB write/read stress.
3. **Redis Revocation Key Cache (Allow-list / Blocklist):**
   * *Mechanism:* Revoked token IDs (`SessionID`) are cached in Redis with a TTL matching the token's remaining lifespan.
   * *Impact:* Very high performance, but memory requirements scale linearly with the number of concurrent active invalidations.
4. **Redis-Backed Bloom Filter with Precise Cache Fallback:**
   * *Mechanism:* Revoked session IDs are mapped into a Redis Bloom Filter. Gateways query the Bloom Filter first. If it returns false (100% accurate negative), access is granted instantly. If true (potential false positive), the gateway performs a precise key lookup in Redis.
   * *Impact:* Exceptional performance, microsecond execution, and highly optimized memory scaling.

### Architectural Recommendation:
**Option 4: Redis-Backed Bloom Filter with fallback.** It achieves the absolute best balance of microsecond check speeds and negligible RAM footprint, maintaining horizontal scalability at the API Gateway ingress layer.

---

## 9. Authorization Engine Caching & Scalability Blueprint

To support dynamic database-driven PBAC and ABAC without performance degradation, the following scalability strategies are enforced:

### A. Go Memory Radical (Radix Tree) Compilation
Upon startup and upon receiving cache invalidation events, each service compiles active dynamic rules into specialized in-memory Go Radix Trees. Evaluating structured trees of IP ranges, actions, and resources is extremely fast ($O(K)$ complexity where $K$ is key length), avoiding slow runtime database fetches or regular expression iterations.

### B. Two-Tier Caching Topology

```
Ingress Request
      │
      ▼
┌──────────────┐      Hit      ┌────────────────────────────────┐
│  Local Go    │──────────────>│ Allow/Deny Verdict (Instant)   │
│  L1 Cache    │               └────────────────────────────────┘
└──────────────┘
      │ Miss
      ▼
┌──────────────┐      Hit      ┌────────────────────────────────┐
│  Redis L2    │──────────────>│ Populate L1 Cache & Return     │
│  Hash Cache  │               └────────────────────────────────┘
└──────────────┘
      │ Miss
      ▼
┌──────────────┐
│ Go Policy    │───> Compile Verdict ───> Populate L2 Cache & L1
│ Radix Tree   │
└──────────────┘
```

1. **L1 Cache (In-Memory Go):** Caches final evaluation decisions (e.g. `SubjectID:Action:ResourceID` = `Allow`) on the local node with a highly restrictive 1-minute TTL.
2. **L2 Cache (Distributed Redis):** Shared across microservice nodes, hashing evaluations with a 10-minute TTL.

### C. Kafka-Driven Cache Invalidation
When an administrator modifies a policy, assigns a role, or suspends an identity, the system publishes a transactional event to the `identity.policy.updated` Kafka topic. 
* All running application instances consume this event.
* The local L1 caches are cleared instantly.
* The matching L2 Redis cache keys are invalidated, triggering a clean Radix compilation on the next evaluation request.
