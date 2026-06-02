# ZoikoNex Identity & Tenancy Event Contract Specification

This specification formalizes the event-driven interface schemas, topic design, message semantics, ordering keys, versioning strategies, and idempotency criteria for the **Identity & Tenancy Service** operating on the ZoikoNex Apache Kafka message broker.

---

## 1. Domain vs. Integration Events

To prevent architectural coupling, we define two categories of asynchronous messages:
* **Domain Events (Internal):** Used for intra-service communication, state orchestration, or populating local caches. Mapped to thin payloads.
* **Integration Events (Shared/External):** Published globally to the platform broker. These represent critical business milestones and are consumed by downstream microservices (e.g., Billing, Customer Management, Network Operations). Mapped to **Payload-Complete** contracts to prevent synchronous API fallback loops.

---

## 2. Dynamic Kafka Topic Design

To balance throughput, message ordering, and partition load in our multi-tenant system, we enforce standard Kafka topic configurations:

```
Shared Platform Broker (Apache Kafka)
├── Topic: tenancy.tenant.events
│   ├── Key: TenantID
│   └── Configurations: 6 Partitions, Min ISR: 2, Cleanup Policy: Compact
├── Topic: identity.user.events
│   ├── Key: TenantID:UserID
│   └── Configurations: 12 Partitions, Min ISR: 2, Cleanup Policy: Delete (365 days retention)
├── Topic: identity.service-account.events
│   ├── Key: TenantID:ServiceAccountID
│   └── Configurations: 6 Partitions, Min ISR: 2, Cleanup Policy: Delete (90 days retention)
└── Topic: authorization.policy.events
    ├── Key: TenantID
    └── Configurations: 6 Partitions, Min ISR: 2, Cleanup Policy: Compact
```

### Key Configurations:
* **Compact Cleanup Policy:** Enabled for reference-heavy topics (e.g. Tenants, Policies) to ensure downstream consumers starting up can always reconstruct the latest state of the platform without hitting the primary database.
* **Delete Cleanup Policy:** Enabled for operational transactions (e.g. Session starts, API key rotations) with strict retention windows.
* **Min In-Sync Replicas (ISR) = 2:** Combined with `acks=all` at publishers to guarantee zero-loss messaging.

---

## 3. Integration Event Catalog (Platform Contracts)

This catalog details the public integration contracts published to the shared ZoikoNex message broker.

### A. `TenantProvisioned` (Integration Event)
* **Publisher Aggregate:** `Tenant`
* **Trigger Condition:** Executed atomically when a new tenant record is successfully validated and committed to `tenancy.tenants`.
* **Payload Contract (Conceptual JSON Schema):**
  ```json
  {
    "event_id": "UUIDv4",
    "event_type": "tenancy.tenant.provisioned",
    "timestamp": "ISO-8601 UTC timestamp",
    "data": {
      "tenant_id": "UUIDv4",
      "name": "String",
      "domain_suffix": "String",
      "status": "String (Provisioned)",
      "brands": [
        {
          "brand_id": "UUIDv4",
          "name": "String",
          "code_name": "String"
        }
      ]
    }
  }
  ```
* **Idempotency Requirements:** Consumers must deduplicate using `event_id` in their local database tables.
* **Ordering Requirements:** Strict ordering by `TenantID` partition key.
* **Replay Requirements:** Safe. Consumers can replay historical logs to rebuild tenant mapping caches.
* **Retention Requirements:** Compacted (infinite retention of last known state).
* **Consumer Expectations:**
  * Downstream services (Billing, Network) must dynamically provision isolated tenant resources (e.g. schema allocation, default routing profiles).

---

### B. `UserSuspended` (Integration Event)
* **Publisher Aggregate:** `User`
* **Trigger Condition:** Fired when a user is locked out by an administrator or suspended due to billing compliance violations.
* **Payload Contract (Conceptual JSON Schema):**
  ```json
  {
    "event_id": "UUIDv4",
    "event_type": "identity.user.suspended",
    "timestamp": "ISO-8601 UTC timestamp",
    "data": {
      "user_id": "UUIDv4",
      "tenant_id": "UUIDv4",
      "brand_id": "UUIDv4",
      "reason": "String",
      "suspended_at": "ISO-8601 UTC timestamp"
    }
  }
  ```
* **Idempotency Requirements:** Consumer operations must be idempotent based on `user_id + suspended_at` check.
* **Ordering Requirements:** Strict ordering by `TenantID:UserID` partition key.
* **Replay Requirements:** Replaying forces downstream systems to re-verify active worker contexts.
* **Retention Requirements:** 365 Days.
* **Consumer Expectations:**
  * Active sessions must be terminated instantly in Redis caches.
  * Downstream background processes must suspend ongoing user-driven workflows (e.g. active telecom orders).

---

### C. `AccessPolicyModified` (Integration Event)
* **Publisher Aggregate:** `AccessPolicy`
* **Trigger Condition:** Fired when an administrator modifies a policy ruleset or role mapping in the database.
* **Payload Contract (Conceptual JSON Schema):**
  ```json
  {
    "event_id": "UUIDv4",
    "event_type": "authorization.policy.modified",
    "timestamp": "ISO-8601 UTC timestamp",
    "data": {
      "policy_id": "UUIDv4",
      "tenant_id": "UUIDv4",
      "subject_id": "UUIDv4",
      "subject_type": "String (User|ServiceAccount|Group)",
      "signature": "String (HMAC Verification Hash)"
    }
  }
  ```
* **Idempotency Requirements:** Dynamic. Purging cache is naturally idempotent.
* **Ordering Requirements:** Ordered by `TenantID`.
* **Replay Requirements:** High impact. Replaying re-triggers cache invalidation across all nodes.
* **Retention Requirements:** Compacted.
* **Consumer Expectations:**
  * Downstream authorization middleware must immediately evict L1 and L2 caches for the specific subject ID.

---

## 4. Domain Event Catalog (Internal Contracts)

These thin events are consumed exclusively by internal packages of the Identity & Tenancy microservice.

| Event Name | Publisher (Aggregate) | Trigger Condition | Payload Details | Consumer Expectation |
| :--- | :--- | :--- | :--- | :--- |
| `CredentialFailed` | `Credential` | Password authentication mismatch recorded. | `CredentialID, IdentityID, FailureCount, ClientIP, Timestamp` | Increments failure count; triggers account locking if count reaches 5. |
| `CredentialLocked` | `Credential` | Failure threshold count exceeded. | `CredentialID, IdentityID, LockedAt` | Publishes outbox event; triggers lock alert email activity in Temporal. |
| `SessionStarted` | `Session` | Successful authentication session created. | `SessionID, UserID, TenantID, DeviceFingerprint, ExpiresAt` | Inserts session trace audit; registers active count metric in Prometheus. |
| `SessionRevoked` | `Session` | User signs out or session is terminated by admin. | `SessionID, UserID, TenantID, RevokedAt` | Publishes key signature to the distributed Redis revocation Bloom Filter. |
| `APIKeyIssued` | `APIKey` | Service account API key generated. | `APIKeyID, ServiceAccountID, TokenPrefix, Hash, ExpiresAt` | Registers active key metadata; logs security event in audit context. |

---

## 5. Event Versioning Strategy

To guarantee zero-downtime microservice operations, the event system enforces strict **Proto3 Schema Registry Versioning Guidelines**:

### A. Backward-Compatible Mutations Only
When updating event payload contracts, only backward-compatible modifications are allowed:
* **Additions:** New attributes must be added as optional/nullable fields.
* **Removals:** Fields must never be physically removed from historical schemas. Deprecated fields are marked as `deprecated = true` but must remain in the protobuf contract to support historical replays.
* **Types:** Modifying the data type of an existing attribute is strictly forbidden. A new field must be declared instead.

### B. Major Versioning Topology
When a breaking schema alteration is unavoidable (e.g. changing structure semantics):
1. **Declare New Topic:** A new major version topic is created (e.g. `identity.user.events.v2`).
2. **Dual-Publishing Phase:** The Outbox Processor is updated to publish to both `identity.user.events.v1` and `v2` concurrently.
3. **Consumer Migration:** Downstream consumer services are upgraded in phases to subscribe to `v2`.
4. **Deprecate v1:** Once all consumers are verified on `v2`, the `v1` topic is dropped.

---

## 6. Event Governance Rules

To preserve structural design integrity, developers must comply with the following four event-driven mandates:

1. **Transactional Outbox Mandate:** All domain and integration events must be generated atomically via database outbox inserts committed in the local transaction of the aggregate. Sending events directly to Kafka within the application thread is strictly forbidden.
2. **Payload Completeness for Integration Events:** Integration events must contain the complete structural state of the modified aggregate (payload-complete). This ensures downstream services do not need to execute synchronous gRPC "callbacks" to fetch missing properties, completely decoupling services.
3. **Idempotency Defensibility:** All consumers must deploy a deduplication interceptor. Before executing a write action, consumers must verify `event_id` presence in a local transaction table or a Redis-backed bloom filter with TTL.
4. **Ordering Verification:** Kafka partition keys must incorporate the aggregate root isolation keys (`TenantID` or `TenantID:UserID`) to ensure strict in-order execution of sequential state alterations.
