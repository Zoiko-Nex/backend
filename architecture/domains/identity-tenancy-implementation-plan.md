# ZoikoNex Identity & Tenancy Service Build & Implementation Plan

This build plan defines the physical compilation order, package layout, migration sequence, and validation strategies for backend teams developing the **Identity & Tenancy microservice**.

---

## 1. Clean Package Dependency Layout

The service enforces strict **Inward-Facing Dependencies**. Packages at outer boundaries may import inward packages, but inward layers must never hold imports referencing outer adapters.

```
┌────────────────────────────────────────────────────────┐
│  Delivery / Presentation (HTTP, gRPC, Temporal, Kafka) │
└───────────────────────────┬────────────────────────────┘
                            │ imports
                            ▼
┌────────────────────────────────────────────────────────┐
│  Usecase / Application Services (Orchestrates Rules)   │
└───────────────────────────┬────────────────────────────┘
                            │ imports
                            ▼
┌────────────────────────────────────────────────────────┐
│  Domain / Aggregate Layer (Entities, Invariants, VOs)  │
└────────────────────────────────────────────────────────┘
                            ▲
                            │ implements interfaces
┌───────────────────────────┴────────────────────────────┐
│  Repository / Persistence Adapters (Postgres, Redis)    │
└────────────────────────────────────────────────────────┘
```

---

## 2. Step-by-Step Build Order Specification

Backend engineering teams must execute implementation in strict dependency order:

```
Domain Entities -> Repository Interfaces -> SQL Schema Migrations -> PostgreSQL Store Adapters -> Usecases -> gRPC/HTTP Delivery Handlers
```

### Phase 1: Pure Domain Layer (Domain Contexts)
* **Action:** Build domain aggregates, entities, value objects, and repository interface structures in `/internal/domain/`.
* **Constraint:** Zero imports outside of standard Go library libraries. No SQL drivers, gRPC libraries, or telemetry integrations are allowed in this layer.

### Phase 2: Protobuf & Code Generation (Proto Specs)
* **Action:** Draft `.proto` contract files and compile them utilizing the Go gRPC compiler plugins, producing generated structures under `/internal/delivery/grpc/pb/`.

### Phase 3: Database Schema Migrations Setup
* **Action:** Create Raw SQL migration scripts inside `/migrations/`.
* **Migration Ordering Constraints:**
  1. `000001_create_tenancy_schema.up.sql` (Creates `tenants` and `brands` lookup structures).
  2. `000002_create_identity_schema.up.sql` (Provisions `users` and `service_accounts` tables referencing tenant IDs).
  3. `000003_create_credential_schema.up.sql` (Provisions `authenticators` separate mapping).
  4. `000004_create_authorization_schema.up.sql` (Provisions `roles`, `permissions`, `policies`, and `groups` tables).
  5. `000005_create_audit_schema.up.sql` (Provisions `audit_trails` range-partitioned tables and `outbox` queues).

### Phase 4: Repository Layer Implementation (Persistence)
* **Action:** Build Postgres and Redis storage adapters under `/internal/repository/`.
* **Constraint:** All storage operations must fulfill the interface requirements defined in the Domain Layer.

### Phase 5: Usecase Orchestration Layer
* **Action:** Write business services under `/internal/usecase/` executing transactional queries, security step-ups, and cache validations.

### Phase 6: Delivery Handlers (Ingress Boundaries)
* **Action:** Build gRPC controllers under `/internal/delivery/grpc/` and REST/OIDC controllers under `/internal/delivery/http/`, mapping models to the generated Protobuf stubs.

---

## 3. Comprehensive Testing Strategy

Engineering teams must deliver complete test suites at three independent levels:

```mermaid
graph TD
    A[Go Unit Tests: Mocks] -->|Fast Verification| B[Integration Tests: Testcontainers]
    B -->|Schema & WAL validations| C[System E2E Tests: Temporal/Kafka loops]
```

### A. Unit Level (Use Cases & Aggregates)
* **Targets:** Pure Go invariants check, state machines validation, and use case interfaces.
* **Paradigm:** Use mock interfaces generated via `mockgen` for repository calls. No running databases are required.
* **Goal:** Coverage > 85% of core domain packages.

### B. Integration Level (Database Adapters & Outbox CDC)
* **Targets:** SQL query execution, indexes verify, Redis cache invalidation triggers, and optimistic lock checks.
* **Paradigm:** Utilize **Testcontainers Go** to dynamically spin up Docker instances of PostgreSQL, Redis, and a local HashiCorp Vault on a random port for every run, ensuring isolated, side-effect-free database integrations.

### C. End-to-End System Level (Distributed Flows)
* **Targets:** Complete OIDC auth code flow PKCE exchanges, Temporal tenant provisioning sagas, and Kafka outbox WAL streaming checks.
* **Paradigm:** Execute multi-service integration assertions utilizing a localized Docker Compose stack.
