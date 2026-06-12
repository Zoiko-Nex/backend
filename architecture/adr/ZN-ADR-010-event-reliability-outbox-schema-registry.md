# ZN-ADR-010 — Event Reliability: Transactional Outbox & Schema Registry

| Field            | Value                                                              |
|------------------|--------------------------------------------------------------------|
| **ADR ID**       | ZN-ADR-010                                                         |
| **Title**        | Event Reliability: Transactional Outbox & Schema Registry          |
| **Status**       | Accepted                                                           |
| **Date**         | 2026-06-12                                                         |
| **Deciders**     | Global CTO, Chief Architect, Backend Lead, Platform Engineering    |
| **Priority**     | P0 — Hard Gate                                                     |
| **Supersedes**   | ZN-ADR-002 (extends platform-wide from Identity & Tenancy only)    |

---

## Context

ZN-ADR-002 established the transactional outbox pattern for the Identity & Tenancy service. That decision was correct and must now be formalised as a **platform-wide** binding rule.

The core risk is simple: a database write can succeed while a direct Kafka publish fails, silently losing a revenue-bearing event. Under best-effort publishing, billing, charging, provisioning, and settlement events could be lost without any alert, leaving the platform with inconsistent state and undetectable financial leakage.

A second risk is schema drift: as event payloads evolve, consumers may receive payloads they cannot deserialise. Without a schema registry acting as a compatibility gate, breaking changes ship without warning.

---

## Decision

### 1. Transactional Outbox — Universal Requirement

Every domain service that emits events MUST use the transactional outbox pattern. There are no exceptions.

**Rule:** The outbox row is written in the **same database transaction** as the aggregate state change. The event is not published to Kafka until the outbox row is committed.

```
BEGIN TRANSACTION
  UPDATE orders SET status = 'CONFIRMED' WHERE order_id = $1
  INSERT INTO ordering.outbox (aggregate_type, aggregate_id, event_type, payload_json, status)
    VALUES ('Order', $1, 'ordering.order.confirmed.v1', $payload, 'PENDING')
COMMIT

-- Relay (separate process) polls/CDCs the outbox and publishes to Kafka
-- Marks row PROCESSED after Kafka ack
```

**Standard Outbox Schema** (every domain must implement):

```sql
CREATE TABLE <schema>.outbox (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    aggregate_type  VARCHAR(100) NOT NULL,
    aggregate_id    UUID         NOT NULL,
    event_type      VARCHAR(255) NOT NULL,
    payload_json    JSONB        NOT NULL,
    status          VARCHAR(50)  NOT NULL DEFAULT 'PENDING'
                        CHECK (status IN ('PENDING', 'PROCESSED', 'FAILED')),
    retry_count     INT          NOT NULL DEFAULT 0,
    last_error      TEXT,
    schema_version  VARCHAR(20)  NOT NULL DEFAULT 'v1',
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    processed_at    TIMESTAMPTZ,
    CONSTRAINT chk_retry_count CHECK (retry_count >= 0)
);

CREATE INDEX idx_outbox_pending ON <schema>.outbox (created_at ASC)
    WHERE status = 'PENDING';
```

### 2. Outbox Relay

Two relay strategies are approved (service teams choose one per service):

| Strategy | Description | Use When |
|---|---|---|
| **Polling Relay** | Background goroutine polls `WHERE status = 'PENDING'` at configurable interval (default 500ms). | Simpler operational profile; acceptable for most domains. |
| **CDC Relay** (Debezium) | Postgres WAL-based change data capture pushes outbox inserts to Kafka with minimal latency. | Preferred for OCS/charging paths where event latency matters. |

Regardless of strategy:
- Failed publishes increment `retry_count` and set `status = 'FAILED'` after `max_retries` (default 5).
- Failed rows are moved to a Dead Letter Queue topic: `<domain>.outbox.dlq`.
- A DLQ monitor alerts the on-call engineer when DLQ depth > 0.

### 3. At-Least-Once Delivery and Idempotent Consumers

The outbox relay provides **at-least-once delivery** guarantees. Consumers MUST be idempotent.

Idempotency implementation for consumers:

```go
// Consumer checks event_id before processing
func (c *Consumer) Handle(ctx context.Context, evt EventEnvelope) error {
    ok, err := c.dedupeStore.IsProcessed(ctx, evt.EventID)
    if err != nil { return err }
    if ok { return nil } // already processed — safe to skip

    if err := c.processEvent(ctx, evt); err != nil { return err }

    return c.dedupeStore.MarkProcessed(ctx, evt.EventID)
}
```

The deduplication store is a Redis key `dedup:{service}:{event_id}` with a TTL of 72 hours.

### 4. Standard Event Envelope

Every outbox payload MUST use this envelope structure (canonical Go struct in `packages/platform/eventenvelope`):

```json
{
  "event_id":       "uuid-v4",
  "event_name":     "domain.entity.action.v1",
  "event_version":  "v1",
  "occurred_at":    "2026-06-12T09:00:00Z",
  "published_at":   "2026-06-12T09:00:01Z",
  "producer_service": "rating-charging",
  "tenant_id":      "uuid",
  "brand_id":       "uuid",
  "jurisdiction_code": "US-NY",
  "correlation_id": "uuid",
  "causation_id":   "uuid",
  "trace_id":       "uuid",
  "idempotency_key": "uuid",
  "schema_version": "v1",
  "evidence_id":    "uuid",
  "payload": {}
}
```

Fields `event_id`, `event_name`, `occurred_at`, `tenant_id`, `correlation_id`, and `schema_version` are mandatory. All others are mandatory when contextually applicable.

### 5. Event Naming Convention

```
{domain}.{entity}.{action}.{version}
```

Examples:
- `ordering.order.confirmed.v1`
- `billing.invoice.issued.v1`
- `rating.charge.debited.v1`
- `payment.capture.succeeded.v1`
- `kyc.case.approved.v1`

All event names must be registered in the Schema Registry before first publish.

### 6. Schema Registry

**Technology:** Confluent Schema Registry (JSON Schema format, not Avro, for readability).

**Compatibility mode:** `BACKWARD_TRANSITIVE` — new schema versions must be readable by consumers using any previous version.

**Enforcement:**
- CI step `buf-compat` / `schema-compat-check` runs on every PR that modifies event payload definitions.
- Breaking changes (removing required fields, renaming fields, changing types) fail CI.
- Publishing to a Kafka topic with an unregistered schema version fails at the producer (Schema Registry rejects the write).

**Approved Schema Changes:**
- ✅ Adding new optional fields
- ✅ Incrementing the `event_version` (e.g., `v1` → `v2`) with dual-publish window
- ❌ Removing existing fields
- ❌ Renaming fields
- ❌ Changing field types

### 7. Topic Naming and Partitioning

Topic name format: `zoikonex.{domain}.{entity}.{action}` (maps to event name without version suffix).

Partition key: always `tenant_id` for tenant-scoped events, or `subscriber_id` for subscriber-scoped OCS events. Never use random partitioning for ordered-entity events.

### 8. Retention Policies

| Topic Class | Retention | Examples |
|---|---|---|
| Financial / Audit | 7 years | invoices, payments, ledger, evidence, tax |
| Operational | 90 days | orders, provisioning, KYC |
| Debug / Telemetry | 7 days | trace events, health checks |

---

## Rejected Alternatives

| Alternative | Reason Rejected |
|---|---|
| Direct Kafka publish from HTTP/gRPC handler | Transaction commit can succeed while Kafka publish fails — silent event loss. |
| Saga Orchestration (Temporal) as primary event mechanism | Temporal is for long-running workflows; short-lived domain events need lighter weight guarantee. |
| Exactly-once semantics (Kafka transactions) | Requires Kafka transactional producers which add complexity; at-least-once + idempotent consumers achieves the same correctness guarantee. |
| Avro schema format | JSON Schema chosen for human readability during debugging and regulatory review. |

---

## Consequences

### Operational Impact
- Each service requires an outbox relay process (polling goroutine or Debezium connector).
- DLQ monitoring must be added to the observability stack for every domain.
- Schema Registry instance must be provisioned and backed up.

### Migration Impact
- All existing outbox tables must be updated to include `retry_count`, `last_error`, `schema_version`, `processed_at` columns (captured in Phase 2 schema corrections).

---

## Implementation Rules

1. Never publish a Kafka event directly from an HTTP or gRPC handler.
2. The outbox INSERT must be in the same `BeginTx`/`Commit` block as the aggregate state change.
3. Every event payload must validate against a registered schema before insertion into the outbox.
4. Consumers must check `dedup store` on `event_id` before any state mutation.
5. Every domain's DLQ topic must be named `zoikonex.<domain>.dlq` and monitored.
6. `schema_version` must be a string matching the registered schema version (e.g., `"v1"`).

---

## Definition of Done

- [ ] Platform-wide outbox schema (with `retry_count`, `schema_version`, `processed_at`) applied to all services.
- [ ] Polling relay implemented in at least one service with broker-kill test proving zero event loss.
- [ ] Schema Registry deployed and `BACKWARD_TRANSITIVE` compatibility mode active.
- [ ] CI schema compatibility check blocks breaking schema changes.
- [ ] At least one event end-to-end: outbox write → relay publish → consumer dedup → state change.
- [ ] DLQ monitoring alert active.
