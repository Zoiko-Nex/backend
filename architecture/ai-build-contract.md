# ZoikoNex AI Build Contract

This contract converts the ZoikoNex ecosystem guidance into concrete rules for AI coding tools. It is intentionally shorter and stricter than the architecture pack. When generating or modifying code, follow this file first, then the domain documents under `architecture/domains/`.

## Required Reading Order

1. `architecture/registry.md`
2. `architecture/ai-build-contract.md`
3. `architecture/domains/18-domain-ownership-map.md`
4. `architecture/domains/platform-interface-control-spec-v2.3.md`
5. The specific domain design, database, event, proto, and implementation plan for the service being edited.

## Non-Negotiable Platform Rules

1. One domain owns each source of truth. Do not duplicate ownership across services.
2. Domain databases are isolated. Never join across domain databases or schemas owned by another service.
3. Every tenant-scoped table access must include tenant context in the application path and tenant filtering in SQL.
4. Every mutating command that creates money, provisioning, orders, payments, sessions, policy changes, or partner state must be idempotent.
5. Every domain event must be written through the transactional outbox inside the same transaction as the aggregate state change.
6. Do not publish Kafka events directly from HTTP or gRPC handlers.
7. Do not call third-party providers directly from business domains. Use the Integration & Ecosystem adapter boundary.
8. Do not hardcode jurisdiction, tax, currency, language, rounding, invoice, dunning, retention, or regulatory behavior.
9. Do not store raw card data, raw secrets, plaintext passwords, private keys, or unvaulted provider credentials.
10. Do not silently edit issued financial truth. Use reversal, adjustment, credit note, debit note, cancellation, reissue, ledger, and evidence workflows.

## Go Service Structure

Use the existing clean architecture layout:

```text
internal/domain      Pure aggregates, entities, value objects, invariants.
internal/usecase     Transaction boundaries, orchestration, outbox writes.
internal/repository  PostgreSQL, Redis, object storage, cache adapters.
internal/delivery    HTTP, gRPC, Kafka, Temporal, webhook ingress/egress.
```

Rules:

1. `context.Context` is always the first parameter for delivery, usecase, and repository methods.
2. Usecase methods own mutating transaction boundaries through `TxManager.WithinTransaction`.
3. Domain packages must not import database, HTTP, gRPC, Kafka, Redis, or config packages.
4. Repository methods must not invent business decisions. They persist and retrieve already-decided state.
5. Delivery handlers must translate protocol payloads into usecase commands and return standard errors.

## Context And Isolation

Required request context:

1. `Authorization`
2. `X-Tenant-Id`
3. `X-Correlation-Id`
4. `X-Brand-Id` when the workflow is brand-scoped
5. `Idempotency-Key` for mutating operations
6. Jurisdiction context when the operation is jurisdiction-sensitive

Implementation rules:

1. Validate UUID headers before writing them into context.
2. Reject missing tenant context unless the route is explicitly listed as a bootstrap exception.
3. Reject missing correlation context at external boundaries or generate one only at the gateway edge.
4. Never replace missing tenant or correlation IDs with zero UUIDs in persisted events.
5. SQL for tenant-owned data must use `tenant_id = $n` or an equivalent scoped predicate.

## API And Error Rules

External HTTP APIs use `/v{major}/{plural-resource}`.

Every REST error payload must be:

```json
{
  "code": "ERROR_CODE",
  "message": "Human-readable message",
  "details": {},
  "correlation_id": "uuid",
  "retryable": false
}
```

Allowed broad error categories:

1. `INVALID_INPUT`
2. `UNAUTHORIZED`
3. `INSUFFICIENT_BALANCE`
4. `EXPIRED_PLAN`
5. `INTERNAL_ERROR`
6. `PROVIDER_TIMEOUT`

## Event Rules

Events use the name format:

```text
domain.entity.action.v1
```

Every outbox payload must use:

```json
{
  "event_name": "domain.entity.action.v1",
  "event_id": "uuid",
  "occurred_at": "ISO-8601 UTC timestamp",
  "tenant_id": "uuid",
  "correlation_id": "uuid",
  "payload": {}
}
```

Rules:

1. Events are immutable once persisted.
2. Integration events must be payload-complete enough to avoid synchronous callback reads.
3. Consumers must deduplicate by `event_id` before writing state.
4. Financial, settlement, tax, ledger, and evidence events require long-retention topics and replay-safe schemas.

## Billing Platform Rules

1. Product Catalog owns versioned commercial law.
2. Rating must reference the catalog version active at event time.
3. Tax must be resolved by the Tax & Jurisdiction domain, not hardcoded in billing.
4. Every monetary amount must carry currency and exact precision semantics.
5. FX conversions must persist rate ID, source, timestamp, base currency, target currency, and rate used.
6. Invoices become immutable once issued.
7. Payments store provider tokens and references, never raw cardholder data.
8. Every partner-cost charge must carry cost lineage at rating time.
9. Revenue Assurance must be able to trace product rule, usage, rating, tax, invoice, payment, settlement, ledger, and evidence.

## AI Guardrails

AI may generate code, tests, migrations, docs, and adapter skeletons. AI must not:

1. Change financial truth without an explicit governed workflow.
2. Suspend customers, approve refunds, alter tax, erase data, or submit regulatory reports autonomously.
3. Invent new domain ownership when the ownership map already assigns the truth.
4. Add country-specific branches where policy runtime data should decide behavior.
5. Bypass architecture docs because the requested change appears small.

## Fitness Checks Before Completion

Before considering a change complete, run the strongest local checks available:

1. `go test ./...` for Go services.
2. OpenAPI lint when REST contracts change.
3. Buf/proto lint and compatibility checks when protobuf changes.
4. Migration up/down validation when SQL changes.
5. Architecture checks for tenant filtering, outbox use, idempotency, and standard error shape when those surfaces are touched.
