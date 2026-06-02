# ZoikoNex Identity & Tenancy Database Design Specification

This specification formalizes the physical database design, table relationships, constraints, indexes, views, and migration strategies for the **Identity & Tenancy Service** operating inside the PostgreSQL database `zoikonex_identity_tenancy`.

---

## 1. Database Schema Layout

To maintain strict domain isolation at the persistence tier, the database is partitioned into five isolated schemas:

```
zoikonex_identity_tenancy (PostgreSQL Database)
├── Schema: tenancy
│   ├── Table: tenants (Tenant Aggregate Root)
│   └── Table: brands (Brand logical entity)
├── Schema: identity
│   ├── Table: users (Human User Aggregate Root)
│   ├── Table: service_accounts (Machine ServiceAccount Aggregate Root)
│   ├── Table: api_keys (APIKey Aggregate Root)
│   └── Table: client_credentials (ClientCredential Aggregate Root)
├── Schema: credential
│   ├── Table: authenticators (Credential Aggregate Root)
│   ├── Table: password_history (Value Object records)
│   └── Table: webauthn_credentials (Entity records)
├── Schema: authorization
│   ├── Table: roles (Role Aggregate Root)
│   ├── Table: permissions (Permission Aggregate Root)
│   ├── Table: access_policies (AccessPolicy Aggregate Root)
│   ├── Table: groups (Group Aggregate Root)
│   └── Table: group_members (Relation mapping)
└── Schema: audit
    ├── Table: audit_trails (AuditTrail Aggregate Root - partitioned)
    └── Table: outbox (Transactional Outbox events schema)
```

---

## 2. Table Ownership Matrix & Cross-Schema References

| PostgreSQL Schema | Table Name | Owned Aggregate / Context | Storage Engine |
| :--- | :--- | :--- | :--- |
| `tenancy` | `tenants` | `Tenant` (Tenancy Context) | PostgreSQL (Relational) |
| `tenancy` | `brands` | `Brand` logical entity (Tenancy Context) | PostgreSQL (Relational) |
| `identity` | `users` | `User` (Human Identity Context) | PostgreSQL (Relational) |
| `identity` | `service_accounts` | `ServiceAccount` (Machine Identity Context) | PostgreSQL (Relational) |
| `identity` | `api_keys` | `APIKey` (Machine Identity Context) | PostgreSQL (Relational) |
| `identity` | `client_credentials` | `ClientCredential` (Machine Identity Context) | PostgreSQL (Relational) |
| `credential` | `authenticators` | `Credential` (Credential Context) | PostgreSQL (Relational) |
| `credential` | `password_history` | Password History (Credential Context) | PostgreSQL (Relational) |
| `credential` | `webauthn_credentials`| WebAuthn Credentials (Credential Context) | PostgreSQL (Relational) |
| `authorization` | `roles` | `Role` (Authorization Context) | PostgreSQL (Relational) |
| `authorization` | `permissions` | `Permission` (Authorization Context) | PostgreSQL (Relational) |
| `authorization` | `access_policies` | `AccessPolicy` (Authorization Context) | PostgreSQL (Relational JSONB) |
| `authorization` | `groups` | `Group` (Authorization Context) | PostgreSQL (Relational) |
| `authorization` | `group_members` | Group Memberships (Authorization Context) | PostgreSQL (Relational) |
| `audit` | `audit_trails` | `AuditTrail` (Audit Context) | PostgreSQL (Partitioned Relational) |
| `audit` | `outbox` | Transactional Outbox (Audit/Event Context) | PostgreSQL (Relational) |

### Cross-Schema Reference Strategy:
* **Strict Decoupling Rule:** Under no circumstance may any table in one schema establish a physical database-level **Foreign Key (FK)** constraint targeting a table in another schema.
* **ID-Only Binding:** Connections across schemas are maintained using logical UUID fields (e.g. `identity.users` stores `credential_id UUID` mapping to `credential.authenticators.id` but holds no SQL foreign key constraint).
* **Cross-Schema Joins:** Developers must not execute SQL joins across separate schemas inside application queries. All cross-schema references are resolved at the Go application use-case layer or via asynchronous event consumption.

---

## 3. Physical Database Specification per Aggregate

### A. Tenant Aggregate
* **Tables:**
  * `tenancy.tenants`: Stores root tenant IDs, names, domains, and statuses.
  * `tenancy.brands`: Stores child brand IDs, names, code-names, and tenant bindings.
* **Relationships:**
  * One-to-Many foreign key constraint from `tenancy.brands.tenant_id` to `tenancy.tenants.id` (`ON DELETE CASCADE`).
* **Constraints:**
  * `tenants.id` and `brands.id`: Primary Keys (`UUIDv4`).
  * `tenants.status`: `CHECK (status IN ('Provisioned', 'Active', 'Suspended', 'Archived'))`.
* **Indexes:**
  * Case-insensitive Unique Index: `CREATE UNIQUE INDEX idx_tenants_domain_lower ON tenancy.tenants (LOWER(domain_suffix))`.
  * Index on Brand Foreign Key: `CREATE INDEX idx_brands_tenant_id ON tenancy.brands (tenant_id)`.
* **Partitioning Strategy:** None.
* **Audit Requirements:** Outbox event triggers for lifecycle updates.
* **Outbox Integration:** Commits write to `audit.outbox` in the same transaction.

---

### B. User Aggregate
* **Tables:**
  * `identity.users`: Stores user profiles, emails, full names, statuses, and credential link IDs.
* **Constraints:**
  * `users.id`: Primary Key (`UUIDv4`).
  * `users.status`: `CHECK (status IN ('Registered', 'Active', 'Suspended', 'Terminated'))`.
* **Indexes:**
  * Composite Unique Index: `CREATE UNIQUE INDEX idx_users_tenant_email ON identity.users (tenant_id, LOWER(email))`. Enforces email uniqueness *only* within a tenant boundary, supporting multi-tenant email overlaps.
  * Index on status for routing: `CREATE INDEX idx_users_tenant_status ON identity.users (tenant_id, status)`.
* **Partitioning Strategy:** Hash partitioned by `tenant_id` for massive scale deployment.
* **Audit Requirements:** PII elements Full Name and Phone Number are column-encrypted. Terminations anonymize values.
* **Outbox Integration:** Writes to `audit.outbox` upon creation, suspension, or termination.

---

### C. ServiceAccount Aggregate
* **Tables:**
  * `identity.service_accounts`: Stores machine technical names, descriptions, and statuses.
* **Constraints:**
  * `service_accounts.id`: Primary Key (`UUIDv4`).
  * `service_accounts.status`: `CHECK (status IN ('Active', 'Suspended', 'Terminated'))`.
* **Indexes:**
  * Unique Composite Index: `CREATE UNIQUE INDEX idx_sa_tenant_name ON identity.service_accounts (tenant_id, LOWER(technical_name))`.
* **Outbox Integration:** Writes to `audit.outbox`.

---

### D. Credential Aggregate
* **Tables:**
  * `credential.authenticators`: Stores cryptographic hashes, MFA totp secrets, and lock counts.
  * `credential.password_history`: Stores past password hashes for historical matching.
  * `credential.webauthn_credentials`: Stores public key values and counter tracking.
* **Relationships:**
  * One-to-Many FK constraint from `credential.password_history.authenticator_id` to `credential.authenticators.id` (`ON DELETE CASCADE`).
  * One-to-Many FK constraint from `credential.webauthn_credentials.authenticator_id` to `credential.authenticators.id` (`ON DELETE CASCADE`).
* **Constraints:**
  * `authenticators.failure_count`: `CHECK (failure_count >= 0)`.
* **Indexes:**
  * Index on user lookup: `CREATE UNIQUE INDEX idx_credentials_identity ON credential.authenticators (identity_id)`.
  * Index on histories: `CREATE INDEX idx_pw_history_auth ON credential.password_history (authenticator_id, set_at DESC)`.
* **Outbox Integration:** Failure counts trigger outbox lockout events on transition.

---

### E. APIKey Aggregate
* **Tables:**
  * `identity.api_keys`: Stores technical technical key prefixes, hashes, and expirations.
* **Constraints:**
  * `api_keys.token_hash`: Primary Key or Unique Key.
  * `api_keys.status`: `CHECK (status IN ('Active', 'Revoked', 'Expired'))`.
* **Indexes:**
  * Prefix lookup Index: `CREATE INDEX idx_api_keys_prefix ON identity.api_keys (token_prefix)`.
  * Unique Hash Index: `CREATE UNIQUE INDEX idx_api_keys_hash ON identity.api_keys (token_hash)`.

---

### F. ClientCredential Aggregate
* **Tables:**
  * `identity.client_credentials`: Stores Oauth client IDs, secret hashes, and scopes.
* **Indexes:**
  * Unique ID index: `CREATE UNIQUE INDEX idx_clients_id ON identity.client_credentials (client_id)`.

---

### G. Role Aggregate
* **Tables:**
  * `authorization.roles`: Stores dynamic authorization role definitions.
* **Indexes:**
  * Unique composite index: `CREATE UNIQUE INDEX idx_roles_tenant_name ON authorization.roles (tenant_id, LOWER(name))`.

---

### H. Permission Aggregate
* **Tables:**
  * `authorization.permissions`: Stores dynamic action mappings.
* **Indexes:**
  * Unique index on action: `CREATE UNIQUE INDEX idx_permissions_action ON authorization.permissions (LOWER(action))`.

---

### I. AccessPolicy Aggregate
* **Tables:**
  * `authorization.access_policies`: Stores subject types, IDs, dynamic signatures, and dynamic JSON rule sets.
* **Constraints:**
  * `access_policies.subject_type`: `CHECK (subject_type IN ('User', 'ServiceAccount', 'Group'))`.
* **Indexes:**
  * Lookup index: `CREATE INDEX idx_policies_subject ON authorization.access_policies (tenant_id, subject_type, subject_id)`.
  * GIN Index on rules: `CREATE INDEX idx_policies_rules_json ON authorization.access_policies USING GIN (rules_json)`. Allows high-performance dynamic evaluations of JSON structures in PostgreSQL.

---

### J. Group Aggregate
* **Tables:**
  * `authorization.groups`: Stores group names and tenant scopes.
  * `authorization.group_members`: Map table linking Group IDs to User IDs.
* **Relationships:**
  * FK constraint from `group_members.group_id` to `groups.id` (`ON DELETE CASCADE`).
* **Indexes:**
  * Unique Name index: `CREATE UNIQUE INDEX idx_groups_tenant_name ON authorization.groups (tenant_id, LOWER(name))`.
  * Lookup index: `CREATE INDEX idx_group_members_user ON authorization.group_members (user_id)`.

---

### K. Session Aggregate
* **Tables:**
  * `identity.sessions` (PostgreSQL Session Auditor lookup table).
* **Indexes:**
  * Expired lookup: `CREATE INDEX idx_sessions_expiry ON identity.sessions (expires_at)`.
  * User lookup: `CREATE INDEX idx_sessions_user ON identity.sessions (user_id)`.

---

### L. AuditTrail Aggregate
* **Tables:**
  * `audit.audit_trails` (Partitioned root table).
* **Partitioning Strategy:** **Declarative Range Partitioning by Timestamp (Monthly range partitions)**.
* **Indexes:**
  * Partition-local Index: `CREATE INDEX idx_audit_tenant_time_[YYYYMM] ON audit.audit_trails_[YYYYMM] (tenant_id, timestamp DESC)`.

---

## 4. Query Optimization Considerations

1. **Covering Indexes:** To accelerate standard authentication lookups, user index designs incorporate covering columns:
   `CREATE UNIQUE INDEX idx_users_auth_lookup ON identity.users (tenant_id, LOWER(email)) INCLUDE (id, status, credential_id)`. This allows the gRPC authentication interceptor to fetch all required verification metadata directly from the index RAM, completely bypassing table page reads.
2. **Partial Indexes:** Ephemeral session tables employ partial indexes to minimize index sizes and optimize garbage collection:
   `CREATE INDEX idx_active_sessions ON identity.sessions (user_id) WHERE expires_at > NOW()`.
3. **Prepared Query Plans:** Ensure all Go repository drivers use prepared statements to avoid query planning parsing overhead under high load.

---

## 5. Audit Storage Design & S3 Archiving

To keep primary database sizes optimized and prevent performance degradation:
* **The partition lifecyle:**
  * PostgreSQL holds exactly **6 active monthly partitions** of the `audit.audit_trails` table (representing 180 days of hot data).
  * A monthly cron worker exports the oldest partition (e.g. month-6) in **Apache Parquet** format directly to an S3 bucket (`s3://zoikonex-audit-cold-archive/`).
  * Once the S3 upload checksum is verified, the local partition table is dropped from PostgreSQL: `DROP TABLE audit.audit_trails_YYYYMM`.
  * Query engines desiring historical reports utilize **AWS Athena** to query the Parquet files directly, avoiding hot transactional DB CPU overhead.

---

## 6. Transactional Outbox Table Design

Asynchronous outbox events are persisted in the `audit.outbox` table using a high-throughput, sequential structure:

### Conceptual Outbox Schema:
* `id` (`UUIDv7`): Ensures strict, time-sortable physical ordering of database rows at the disk block layer.
* `aggregate_type` (`VARCHAR(100)`): Represents the publishing aggregate (e.g. `User`, `Tenant`).
* `aggregate_id` (`UUID`): ID of the modified entity.
* `event_type` (`VARCHAR(150)`): Dynamic domain event name (e.g. `UserSuspended`).
* `payload_json` (`JSONB`): Complete, payload-complete event schema.
* `created_at` (`TIMESTAMP WITH TIME ZONE`): Insertion time.

### Outbox Debezium Configuration:
* **Single-Transaction Commitment:** Outbox rows are inserted into `audit.outbox` using the *same* PostgreSQL database connection and local transaction block as the main aggregate update.
* **Debezium WAL Streaming:** The Debezium connector streams database operations directly from the PostgreSQL Write-Ahead Log (WAL) and publishes them to the Kafka cluster in microsecond cycles.
* **Pruning worker:** A lightweight background thread executes in-database cleaning, dropping processed outbox entries older than 24 hours to prevent table bloat.

---

## 7. Database Migration Strategy

To support zero-downtime microservice deployments, all database alterations must satisfy the **Expand and Contract Pattern**:

```
Phase 1: EXPAND
  - Apply backward-compatible migrations (e.g., adding nullable columns, creating new tables, building concurrent indexes).
  - Deploy revised Go code that reads from both old/new locations and writes to both (Double Writing).

Phase 2: MIGRATE
  - Run background migrator workers to backfill old database rows into new structures in small batches (avoiding locks).

Phase 3: CONTRACT
  - Deploy Go code that reads and writes exclusively from the new structure.
  - Apply database-contract migrations (e.g., concurrent drop of old unused columns/tables).
```

### Migration Guardrails:
* **No Blocking DDL Operations:** Altering tables to add columns with defaults or renaming columns under high load is strictly blocked. New columns must be added as nullable.
* **Concurrently Built Indexes:** All new indexes must be built concurrently to prevent table locks: `CREATE INDEX CONCURRENTLY ...`.
* **Migration engine:** The service uses standard `golang-migrate/migrate` integration utilizing version-controlled, isolated SQL files mapped in the `/migrations` folder.
