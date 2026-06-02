# ZoikoNex Identity & Tenancy Repository Build Plan

This plan defines the architectural patterns, database mapping strategies, transaction handlers, and caching topologies used by developers to implement the storage layers of the **Identity & Tenancy microservice**.

---

## 1. Database Store Adapter Pattern

To achieve a clean separation between the business Domain layer and database drivers, every database store utilizes the **Repository Pattern**.

```
┌────────────────────────────────────────┐
│        /internal/domain/user/          │  (Domain Bounded Context)
│  - User Aggregate Root struct          │
│  - UserRepository [Go Interface]       │
└───────────────────▲────────────────────┘
                    │ implements interfaces
┌───────────────────┴────────────────────┐
│      /internal/repository/postgres/    │  (Persistence Adapter)
│  - UserPostgresStore [Go struct]       │
│  - SQL Executor (pgx/v5 connection)   │
└────────────────────────────────────────┘
```

* **Standard Interface Rule:** The repository adapters under `/internal/repository/postgres/` must implement the exact Go interfaces defined inside `/internal/domain/`. Domain use cases interact *only* with interfaces, keeping business logic clean of direct database drivers.

---

## 2. Transaction Boundaries & Outbox Integrations

Guaranteeing at-least-once outbox message publishing requires executing all state writes and outbox table insertions inside a single local transaction block:

### Transaction Decorator Sequence Flow:

```
Usecase thread: ExecuteTransaction()
      │
      ▼
┌──────────────────────────────────────────────┐
│  Begin Local Transaction: SQL 'BEGIN'        │
└──────────────────────────────────────────────┘
      │
      ▼
┌──────────────────────────────────────────────┐
│  Write 1: Update main Aggregate Table        │
└──────────────────────────────────────────────┘
      │
      ▼
┌──────────────────────────────────────────────┐
│  Write 2: Insert Event into Outbox Table     │
└──────────────────────────────────────────────┘
      │
      ▼
┌──────────────────────────────────────────────┐
│  Commit Local Transaction: SQL 'COMMIT'      │
└──────────────────────────────────────────────┘
```

* **Implementation Strategy:** Use case services leverage a transactional manager helper that passes a shared `context.Context` containing the transactional SQL connection (`tx`) down to individual Postgres stores, ensuring atomic commits.

---

## 3. Two-Tier Caching Decorator Pattern

To satisfy microsecond SLAs for high-frequency access check checks, authorization query stores enforce a strict **Caching Decorator Pattern** wrapping PostgreSQL databases.

```
AccessPolicyRepository [Go Interface]
      │
      ├──> Implementation A: accessPolicyCacheDecorator [Redis L2 & Go memory L1 Cache]
      │      (Queries cache. If hit, returns instantly. If miss, delegates to B.)
      │
      └──> Implementation B: accessPolicyPostgresStore [Raw PostgreSQL Database]
             (Queries Postgres SQL tables, maps rows to aggregates.)
```

### Invalidation Logic Sequence:
1. When a policy write occurs via `AuthorizationAdminService`, the write commits to PostgreSQL and inserts a `PolicyPublished` outbox event.
2. The transaction completes, and Debezium streams the WAL outbox row to the `identity.policy.updated` Kafka topic.
3. The cache decorator consumer (listening to Kafka on all running microservice nodes) catches the event and:
   * Evicts the local L1 memory cache key.
   * Evicts the L2 Redis key cache.
   * Compiles the new Radix tree, guaranteeing dynamic data consistency across the cluster.

---

## 4. DB Adapter Mapping Strategy
* **Data Mapping Isolation:** Repository adapters fetch raw SQL rows into flat persistence-only structures (e.g. `gorm` model tags or database structs) and execute mapper transformations to construct domain aggregates (like `User` or `Tenant`) before returning them to Use Cases. Cryptographic secrets are stripped unless explicitly requested by auth contexts, preventing RAM exposure.
