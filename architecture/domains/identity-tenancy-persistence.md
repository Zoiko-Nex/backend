# ZoikoNex Identity & Tenancy Persistence Design Specification

This specification defines the physical persistence, transaction, and isolation architecture for the **Identity & Tenancy Service**. This blueprint details the translation of logical domain aggregates into high-concurrency, low-latency, and zero-leakage database storage designs.

---

## 1. Persistence Architecture Overview

The Identity & Tenancy service utilizes a **Database-per-Domain** isolation strategy implemented within the isolated PostgreSQL database `zoikonex_identity_tenancy`. To prevent context bleeding and enforce clean domain boundaries at the storage layer, five isolated database schemas are instantiated:

```
zoikonex_identity_tenancy (PostgreSQL Database)
├── Schema: tenancy
│   └── (Tenant, Brand persistence mapping tables)
├── Schema: identity
│   └── (User, ServiceAccount, APIKey, ClientCredential mappings)
├── Schema: credential
│   └── (Cryptographic Authenticator mappings)
├── Schema: authorization
│   └── (Role, Permission, AccessPolicy, Group mapping tables)
└── Schema: audit
    └── (Immutable AuditTrail partition tables)
```

Asynchronous outbox events are published via Debezium Change Data Capture (CDC) streaming the Write-Ahead Log (WAL) directly from Postgres to Kafka, bypassing application-level polling cycles.

---

## 2. Aggregate Persistence Specifications

### A. Tenant Aggregate
1. **Persistence Ownership Model:** Owned exclusively by the `tenancy` schema.
2. **Aggregate-to-Storage Mapping Strategy:** PostgreSQL relational structure. The core Tenant aggregate root maps to the main tenant table, and associated `Brand` entities map to a secondary brands table within the same schema.
3. **Transaction Boundaries:** Atomic. A brand creation or deletion must commit in the same local transaction as the parent Tenant aggregate root updates.
4. **Referential Integrity Strategy:** Strict PostgreSQL foreign keys between tenant and brand tables. Downstream contexts hold references via `TenantID` (UUID) columns but execute no physical DB-level foreign keys.
5. **Multi-Tenant Isolation Strategy:** Self-contained parent boundary.
6. **Multi-Brand Isolation Strategy:** Holds child `Brand` records directly as logical entities within its boundary.
7. **Soft Delete vs Hard Delete Rules:** Strict **Soft Delete**. Tenant rows are never deleted. A status field is set to `Archived` to preserve foreign key lookups in downstream historical financial transactions.
8. **Audit Retention Strategy:** Permanent. Retained for historical, legal, and billing validation.
9. **Encryption-at-Rest Requirements:** Standard Transparent Data Encryption (TDE) at the block-storage layer.
10. **Indexing Requirements:** B-Tree index on `DomainSuffix` (case-insensitive indexing using `LOWER()`).
11. **Unique Constraint Requirements:** `DomainSuffix` must be unique in the global table.
12. **Partitioning Requirements:** None. The total number of tenants remains low (< 100k).
13. **Archival Strategy:** Cold archival is not performed. Must remain in hot storage.
14. **Concurrency Control Strategy:** Optimistic Concurrency Control (OCC) using an integer `version` increment column.
15. **Outbox Integration Requirements:** Changes to the tenant state must insert an outbox event in the local transaction.

---

### B. User Aggregate
1. **Persistence Ownership Model:** Owned by the `identity` schema.
2. **Aggregate-to-Storage Mapping Strategy:** PostgreSQL relational table. Holds metadata, emails, names, and a foreign key ID mapping to the `Credential` aggregate in the credential schema.
3. **Transaction Boundaries:** Atomic within `identity` schema. Adding or modifying user profiles commits inside a single SQL transaction.
4. **Referential Integrity Strategy:** Cross-schema references (User -> Credential) are logical only. No physical database-level foreign key constraints are established across schema boundaries to preserve microservice and bounded context isolation.
5. **Multi-Tenant Isolation Strategy:** Logical column isolation via `TenantID`.
6. **Multi-Brand Isolation Strategy:** Logical column isolation via `BrandID`.
7. **Soft Delete vs Hard Delete Rules:** **Soft Delete via Anonymization (GDPR compliance)**. Upon termination, user profile rows are kept to maintain transaction log integrity, but PII data fields (names, emails) are overwritten with cryptographic random strings, and `Status` is set to `Terminated`.
8. **Audit Retention Strategy:** 7 years for compliance and operational tracking.
9. **Encryption-at-Rest Requirements:** Column-level encryption utilizing HashiCorp Vault's transit engine for sensitive PII (Full Name, Phone numbers).
10. **Indexing Requirements:** Composite B-Tree index on `(TenantID, BrandID, Status)`.
11. **Unique Constraint Requirements:** Composite unique constraint on `(TenantID, Email)` to allow the same email across separate tenants but enforce absolute uniqueness within a single tenant.
12. **Partitioning Requirements:** Table partitioning by `TenantID` hash partitions for massive scale (> 10M users).
13. **Archival Strategy:** Terminated and anonymized user accounts are moved to a cold backup archive after 1 year of inactivity.
14. **Concurrency Control Strategy:** Optimistic Concurrency Control (OCC) using a `version` column.
15. **Outbox Integration Requirements:** User creations/suspensions insert outbox events in the local database transaction.

---

### C. ServiceAccount Aggregate
1. **Persistence Ownership Model:** Owned by the `identity` schema.
2. **Aggregate-to-Storage Mapping Strategy:** PostgreSQL relational table mapping machine attributes, descriptions, and Technical Names.
3. **Transaction Boundaries:** Local. Single transaction bounds for SA metadata changes.
4. **Referential Integrity Strategy:** Reference by ID only from downstream APIKey tables.
5. **Multi-Tenant Isolation Strategy:** Logical column isolation via `TenantID`.
6. **Multi-Brand Isolation Strategy:** Logical column isolation via `BrandID`.
7. **Soft Delete vs Hard Delete Rules:** **Soft Delete** via status set to `Terminated`.
8. **Audit Retention Strategy:** Permanent. Crucial for tracing automated system operations.
9. **Encryption-at-Rest Requirements:** Standard block-storage TDE.
10. **Indexing Requirements:** B-Tree index on `(TenantID, TechnicalName)`.
11. **Unique Constraint Requirements:** Unique constraint on `(TenantID, TechnicalName)`.
12. **Partitioning Requirements:** None.
13. **Archival Strategy:** None. Must remain in primary storage.
14. **Concurrency Control Strategy:** OCC via `version` column.
15. **Outbox Integration Requirements:** State updates must write outbox event.

---

### D. Credential Aggregate
1. **Persistence Ownership Model:** Owned exclusively by the `credential` schema.
2. **Aggregate-to-Storage Mapping Strategy:** Relational table for the root `Credential` entity, with child tables for `PasswordHistory` and `WebAuthnCredentials`.
3. **Transaction Boundaries:** Single SQL transaction. Updates to passwords must insert into the password history table in the same commit.
4. **Referential Integrity Strategy:** Decoupled. Holds a logical UUID column `IdentityID` pointing to the `User` aggregate ID.
5. **Multi-Tenant Isolation Strategy:** Inherited logical isolation through the User's `IdentityID` parent lookup.
6. **Multi-Brand Isolation Strategy:** Inherited.
7. **Soft Delete vs Hard Delete Rules:** **Hard Delete** upon user deletion/anonymization. All secret hashes, password histories, and MFA keys are physically purged from the tables.
8. **Audit Retention Strategy:** 1 year for MFA adjustments history.
9. **Encryption-at-Rest Requirements:** Cryptographic hashing (Argon2id) for passwords. Dynamic symmetric envelope encryption for MFA totp keys using HashiCorp Vault.
10. **Indexing Requirements:** B-Tree index on `IdentityID`.
11. **Unique Constraint Requirements:** Unique constraint on `IdentityID`.
12. **Partitioning Requirements:** Hash partitioned by `IdentityID` for scalability under massive scale.
13. **Archival Strategy:** None. Deleted permanently.
14. **Concurrency Control Strategy:** None needed (highly sequential, single-session authentication modifications).
15. **Outbox Integration Requirements:** MFA modifications and credential failures write events to outbox.

---

### E. APIKey Aggregate
1. **Persistence Ownership Model:** Owned by the `identity` schema.
2. **Aggregate-to-Storage Mapping Strategy:** PostgreSQL table storing prefixes, SHA-256 hashes, expirations, and status.
3. **Transaction Boundaries:** Atomic key generation.
4. **Referential Integrity Strategy:** Foreign key to `ServiceAccount` table within the same schema.
5. **Multi-Tenant Isolation Strategy:** Logical column isolation.
6. **Multi-Brand Isolation Strategy:** Logical column isolation.
7. **Soft Delete vs Hard Delete Rules:** **Hard Delete** of active keys upon permanent SA termination. Soft delete (status: `Revoked`) for manual revocations to prevent duplicate prefix allocations.
8. **Audit Retention Strategy:** 3 years for revocation histories.
9. **Encryption-at-Rest Requirements:** **SHA-256 Cryptographic Hashing**. Plaintext API keys are never stored. Only the cryptographically salted hash (`TokenHash`) is persisted.
10. **Indexing Requirements:** Index on `TokenPrefix` and `TokenHash`.
11. **Unique Constraint Requirements:** Unique constraint on `TokenHash`.
12. **Partitioning Requirements:** None.
13. **Archival Strategy:** Revoked/Expired keys are purged from hot database after 90 days.
14. **Concurrency Control Strategy:** None.
15. **Outbox Integration Requirements:** Key issuance/revocations write events to outbox.

---

### F. ClientCredential Aggregate
1. **Persistence Ownership Model:** Owned by the `identity` schema.
2. **Aggregate-to-Storage Mapping Strategy:** PostgreSQL relational table.
3. **Transaction Boundaries:** Atomic secret rotations.
4. **Referential Integrity Strategy:** Foreign key to `ServiceAccount` table.
5. **Multi-Tenant Isolation Strategy:** Logical isolation.
6. **Multi-Brand Isolation Strategy:** Logical isolation.
7. **Soft Delete vs Hard Delete Rules:** **Hard Delete** upon SA deletion.
8. **Audit Retention Strategy:** 7 years.
9. **Encryption-at-Rest Requirements:** Envelope encryption of Client Secrets using HashiCorp Vault keys.
10. **Indexing Requirements:** Index on `ClientID`.
11. **Unique Constraint Requirements:** Global uniqueness enforced on `ClientID`.
12. **Partitioning Requirements:** None.
13. **Archival Strategy:** None.
14. **Concurrency Control Strategy:** OCC via `version` column.
15. **Outbox Integration Requirements:** Writes outbox event on client registration or secret rotations.

---

### G. Role Aggregate
1. **Persistence Ownership Model:** Owned by the `authorization` schema.
2. **Aggregate-to-Storage Mapping Strategy:** PostgreSQL relational table.
3. **Transaction Boundaries:** Single transaction.
4. **Referential Integrity Strategy:** Referenced by dynamic policies using `RoleID` or logical role name strings.
5. **Multi-Tenant Isolation Strategy:** Logical column isolation.
6. **Multi-Brand Isolation Strategy:** Logical column isolation.
7. **Soft Delete vs Hard Delete Rules:** **Hard Delete**. Once deleted, all downstream references are invalidated by cache-eviction event triggers.
8. **Audit Retention Strategy:** Permanent.
9. **Encryption-at-Rest Requirements:** TDE.
10. **Indexing Requirements:** Index on `(TenantID, Name)`.
11. **Unique Constraint Requirements:** Unique constraint on `(TenantID, Name)`.
12. **Partitioning Requirements:** None.
13. **Archival Strategy:** None.
14. **Concurrency Control Strategy:** OCC via `version` column.
15. **Outbox Integration Requirements:** Write outbox event on role updates/deletions.

---

### H. Permission Aggregate
1. **Persistence Ownership Model:** Owned by the `authorization` schema.
2. **Aggregate-to-Storage Mapping Strategy:** PostgreSQL table.
3. **Transaction Boundaries:** Read-heavy. Local transaction.
4. **Referential Integrity Strategy:** Logical.
5. **Multi-Tenant Isolation Strategy:** Global (Platform permissions have `TenantID = NULL`). Local custom tenant permissions hold `TenantID`.
6. **Multi-Brand Isolation Strategy:** None.
7. **Soft Delete vs Hard Delete Rules:** **Hard Delete**.
8. **Audit Retention Strategy:** Permanent.
9. **Encryption-at-Rest Requirements:** TDE.
10. **Indexing Requirements:** Index on `Action`.
11. **Unique Constraint Requirements:** Unique constraint on `Action`.
12. **Partitioning Requirements:** None.
13. **Archival Strategy:** None.
14. **Concurrency Control Strategy:** None.
15. **Outbox Integration Requirements:** Write outbox event on permission adjustments.

---

### I. AccessPolicy Aggregate
1. **Persistence Ownership Model:** Owned by the `authorization` schema.
2. **Aggregate-to-Storage Mapping Strategy:** PostgreSQL relational tables mapping root policies and child value object rules (including `ConditionJSON` fields).
3. **Transaction Boundaries:** Atomic. Policy rules and signature values must commit in the same local transaction.
4. **Referential Integrity Strategy:** Logical ID bindings.
5. **Multi-Tenant Isolation Strategy:** Configurable logical (`TenantID` column) and physical schema isolation. For high-security tenants, this aggregate is stored in an isolated PostgreSQL tenant schema.
6. **Multi-Brand Isolation Strategy:** Logical column isolation.
7. **Soft Delete vs Hard Delete Rules:** **Soft Delete** (status: `Deprecated`). Helps retain historic policy verification trails.
8. **Audit Retention Strategy:** Permanent. Crucial for compliance.
9. **Encryption-at-Rest Requirements:** **Cryptographic Signature Verification**. The policy state is signed symmetrically using HMAC-SHA256, storing the signature in the DB to protect against SQL tampering.
10. **Indexing Requirements:** B-Tree index on `(TenantID, SubjectID, SubjectType)`.
11. **Unique Constraint Requirements:** None. Multiple policies can map to a subject.
12. **Partitioning Requirements:** Range partitioned by `TenantID` hash groups under large deployments.
13. **Archival Strategy:** None.
14. **Concurrency Control Strategy:** OCC via `version` column.
15. **Outbox Integration Requirements:** Policy publishes or status updates must insert an outbox event.

---

### J. Group Aggregate
1. **Persistence Ownership Model:** Owned by the `authorization` schema.
2. **Aggregate-to-Storage Mapping Strategy:** Relational table mapping groups and a child table mapping Group-to-User IDs.
3. **Transaction Boundaries:** Atomic mapping insertions.
4. **Referential Integrity Strategy:** Foreign keys inside the authorization schema.
5. **Multi-Tenant Isolation Strategy:** Logical isolation.
6. **Multi-Brand Isolation Strategy:** Logical isolation.
7. **Soft Delete vs Hard Delete Rules:** **Hard Delete** group mappings upon group deletion.
8. **Audit Retention Strategy:** Permanent.
9. **Encryption-at-Rest Requirements:** TDE.
10. **Indexing Requirements:** B-Tree index on `TenantID`.
11. **Unique Constraint Requirements:** Unique constraint on `(TenantID, Name)`.
12. **Partitioning Requirements:** None.
13. **Archival Strategy:** None.
14. **Concurrency Control Strategy:** OCC via `version` column.
15. **Outbox Integration Requirements:** Writes outbox event on membership changes.

---

### K. Session Aggregate
1. **Persistence Ownership Model:** Owned by the `session` schema.
2. **Aggregate-to-Storage Mapping Strategy:** Dual storage. PostgreSQL acts as the persistent session auditor, and **Redis** acts as the high-speed active session validation engine.
3. **Transaction Boundaries:** Ephemeral. Redis insertions execute under single atomic `SETEX` commands.
4. **Referential Integrity Strategy:** Reference by ID (UserID) only. No DB constraints.
5. **Multi-Tenant Isolation Strategy:** Logical filtering.
6. **Multi-Brand Isolation Strategy:** Logical filtering.
7. **Soft Delete vs Hard Delete Rules:** **Hard Delete**. Session records are physically evicted from Redis upon logout, expiration, or revocation.
8. **Audit Retention Strategy:** 30 days in PostgreSQL session auditing tables.
9. **Encryption-at-Rest Requirements:** Cryptographic hashing of refresh tokens (HMAC-SHA256) inside the database.
10. **Indexing Requirements:** PostgreSQL index on `UserID` and `ExpiresAt`. Redis indexing via fast prefix keys (`session:{UserID}:{SessionID}`).
11. **Unique Constraint Requirements:** Unique constraint on `RefreshTokenHash`.
12. **Partitioning Requirements:** None.
13. **Archival Strategy:** Expired PostgreSQL sessions are purged daily.
14. **Concurrency Control Strategy:** None (ephemeral session state).
15. **Outbox Integration Requirements:** Outbox events are written on session start and explicit session revocations.

---

### L. AuditTrail Aggregate
1. **Persistence Ownership Model:** Owned by the `audit` schema.
2. **Aggregate-to-Storage Mapping Strategy:** PostgreSQL insert-only partitioned tables.
3. **Transaction Boundaries:** Single insert transaction per log record.
4. **Referential Integrity Strategy:** References other aggregates by ID only. No physical constraints (prevents locking issues and blocking database write operations).
5. **Multi-Tenant Isolation Strategy:** Partitioned logical separation.
6. **Multi-Brand Isolation Strategy:** Logical column.
7. **Soft Delete vs Hard Delete Rules:** **NO DELETIONS ALLOWED**. Immutability is enforced at the database level.
8. **Audit Retention Strategy:** 7 years.
9. **Encryption-at-Rest Requirements:** Block-storage TDE. Dynamic cryptographic row-chaining (each row stores `SHA-256(CurrentRowPayload + PrecedingRowHash)`) to detect database tampering.
10. **Indexing Requirements:** Index on `(TenantID, Timestamp)` and `(ActorID, EventType)`.
11. **Unique Constraint Requirements:** None.
12. **Partitioning Requirements:** **PostgreSQL Declarative Range Partitioning by Timestamp (Monthly partitions)**.
13. **Archival Strategy:** Cold archival. After 90 days, partitions are converted to parquet format and backed up to S3-compatible cold storage (S3 select query integration). Local SQL partitions older than 180 days are physically dropped from Postgres.
14. **Concurrency Control Strategy:** None needed (pure append-only structure).
15. **Outbox Integration Requirements:** None. Audit logs consume other microservice events asynchronously; they do not generate outbox records themselves to prevent loops.

---

## 3. Storage Consistency Rules

To prevent data discrepancies across our distributed technology stack (Postgres, Redis, Kafka), the following transactional isolation and caching protocols are enforced:

### A. Transaction Isolation Levels
* **Identity & Tenancy database writes:** Enforce **Read Committed** isolation level in PostgreSQL by default.
* **Authentication attempts & Lockout triggers:** Enforce **Repeatable Read** isolation level inside the Credential schema during auth failure increments to prevent write-skew or race conditions during rapid concurrent login failures.

### B. Read-Your-Own-Writes Cache Synchronization
When a user updates a profile or is suspended, the following write-validation loop executes:
1. The update is committed to PostgreSQL in a single transaction, including the Outbox event.
2. The local Go memory L1 cache key is immediately evicted by the local thread.
3. The shared Redis L2 cache key is marked as "dirty" by writing a short-lived invalidation marker (TTL 5s).
4. Downstream HTTP/gRPC ingress nodes reading the cache and finding the "dirty" marker are forced to fallback to PostgreSQL temporarily until the Kafka `identity.policy.updated` or `user.suspended` event is processed and cache trees are compiled, guaranteeing consistency.

---

## 4. Warm-to-Cold Data Lifecycle Rules

The system maintains a highly automated lifecycle pipeline to keep PostgreSQL storage size optimized:

```
[Hot Storage: PostgreSQL] (0 - 90 Days)
      │
      ▼ (Monthly Cron: Convert old partition to Parquet format)
[Warm Storage: Local S3 bucket] (91 - 180 Days)
      │
      ▼ (S3 Lifecycle Rule: Move to S3 Glacier)
[Cold Storage: AWS S3 Glacier / Deep Archive] (181 Days - 7 Years)
      │
      ▼ (Glacier Retention Expiry)
[Permanent Purge]
```

* **Query Fallback:** Gateways needing historical audit reports older than 90 days execute **Athena / S3 Select** push-down queries, completely avoiding primary PostgreSQL connection overhead.

---

## 5. Persistence Risks & Mitigations

1. **PostgreSQL Connection Starvation:**
   * *Risk:* Concurrent spikes in authentication requests could exhaust PostgreSQL connection pools, blocking core platform operations.
   * *Mitigation:* Deploy **PgBouncer** in session pooling mode in front of PostgreSQL, capped at a maximum of 150 active backend connections. Enforce a strict 50ms query timeout limit for all identity queries.
2. **Audit Write Amplification:**
   * *Risk:* Under high request loads, writing synchronous logs directly to Postgres will degrade transaction throughput.
   * *Mitigation:* Asynchronous outbox streaming coupled with bulk insertions in the Audit Context (batching log records in Go memory buffers up to 1000 events or 100ms before flushing to PostgreSQL in a single transaction).
3. **Cache Stampede (Thundering Herd):**
   * *Risk:* Clearing the Redis L2 authorization cache after a global policy update forces thousands of concurrent request evaluations, causing CPU spikes.
   * *Mitigation:* Implement **Cache Lock Mutexes (using Redis Redlock)**. The first node encountering a cache miss obtains a lock and compiles the dynamic Radix tree, while other nodes wait for 50ms and read the newly populated cache key.

---

## 6. Open Persistence Decisions

### ZN-ADR-004: Concurrency Control Strategy
* **Options:**
  1. **Pessimistic Locking:** Using PostgreSQL `SELECT ... FOR UPDATE` to block concurrent writes.
  2. **Optimistic Locking:** Using a `version` column checks (`UPDATE ... SET version = version + 1 WHERE id = :id AND version = :version`).
* **Verdict:** **Option 2 (Optimistic Locking).** Identity & Tenancy is a highly read-heavy context (99% reads, 1% writes). Pessimistic locking will lead to unnecessary transaction blocking and connection queues. Optimistic locking ensures maximum read throughput and detects write conflicts cleanly without locking tables.

### ZN-ADR-005: Tenant Schema Separation Strategy
* **Options:**
  1. **Logical Isolation (Row-Level):** Filtering all tables using a standard `tenant_id` column.
  2. **Physical Isolation (Schema-per-Tenant):** Dynamically creating a distinct PostgreSQL database schema for every tenant.
* **Verdict:** **Hybrid Architecture.** Standard default isolation uses Logical Row-Level filtering for cost-efficiency. However, the system architecture supports physical Schema-per-Tenant isolation as an optional parameter provisioned via HashiCorp Vault variables. Highly regulated enterprise tenants are dynamically routed to their isolated database schema at the connection pool layer based on the gRPC tenant context interceptor value.
