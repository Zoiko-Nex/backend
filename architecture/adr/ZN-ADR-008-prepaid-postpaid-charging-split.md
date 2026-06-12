# ZN-ADR-008 — Prepaid Online Charging vs. Postpaid Offline Charging Split

| Field            | Value                                                           |
|------------------|-----------------------------------------------------------------|
| **ADR ID**       | ZN-ADR-008                                                      |
| **Title**        | Prepaid Online Charging vs. Postpaid Offline Charging Split     |
| **Status**       | Accepted                                                        |
| **Date**         | 2026-06-12                                                      |
| **Deciders**     | Global CTO, Chief Architect, Charging Lead, Backend Lead        |
| **Priority**     | P0 — Hard Gate                                                  |
| **Supersedes**   | (none — first formal charging architecture ADR)                 |

---

## Context

The original architecture notes treated "Rating" and "Charging" as a single capability with a generic rating module. This is insufficient for a Tier-1 BSS platform.

Prepaid and postpaid are architecturally different machines:

- **Prepaid** requires an **Online Charging System (OCS)**: a real-time, synchronous reserve-and-debit path that must respond within milliseconds. If a prepaid balance is insufficient, the service request must be blocked *before* usage occurs.
- **Postpaid** requires an **Offline Rating and Accumulation** path: usage records are ingested asynchronously, rated against versioned catalog rules, accumulated to an open bill cycle, and invoiced at period end.

A single generic rating module cannot serve both without compromising either latency (for prepaid) or throughput and flexibility (for postpaid). Mixing the paths in shared code creates undefined behavior at the boundary of hybrid plans and makes independent scaling impossible.

---

## Decision

### 1. Two Distinct Charging Paths Within One Domain Service

The `services/rating-charging` service implements two separate internal processing paths. These are **not** two separate microservices — they share the same process boundary, domain package, and database — but they execute through completely separate code paths, schemas, and event flows:

```
rating-charging/
  internal/
    domain/
      ocs/          ← Online Charging (prepaid)
      rating/       ← Offline Rating (postpaid)
      balance/      ← Balance accounts (shared ownership)
```

### 2. Online Charging System (OCS) — Prepaid Path

The OCS path processes service requests synchronously and in real time.

**State machine:**

```
RESERVATION_REQUESTED
  → RESERVED          (balance available, quota locked)
  → AUTHORISED        (network confirmed usage start)
  → DEBITED           (usage ended, final charge applied)
  → REFUND_ISSUED     (unused reservation returned)
  → REJECTED          (balance insufficient or quota exceeded)
  → TIMED_OUT         (reservation expired without debit)
```

**Flow:**

```
Service Request
  → Jurisdiction Check (ask Tax & Jurisdiction domain)
  → Balance / Allowance Check (read balance_accounts)
  → Reservation (write reservation row + outbox event in one transaction)
  → Authorization (confirm reservation valid for network)
  → Usage Update (network reports actual bytes/seconds)
  → Debit (apply actual usage charge; release unused reservation)
  → Evidence write (via Evidence Ledger client)
  → Reconciliation event published
```

**Mandatory OCS guarantees:**
- Balance reservation is atomic — written in the same transaction as the outbox event.
- A timed-out reservation is automatically released by a background sweeper; no manual cleanup.
- Duplicate reservation requests carrying the same `Idempotency-Key` return the existing reservation with no new balance deduction.
- Emergency-service exceptions (defined by jurisdiction policy) may bypass balance checks; this is policy-driven, not hardcoded.
- Fraud signal events are published on every debit; the Fraud & Risk domain consumes them asynchronously.

**Latency target (to be confirmed in NFR ADR):**
- OCS decision (reserve or reject): p99 ≤ 150 ms under normal load.

### 3. Offline Rating — Postpaid Path

The offline rating path processes usage records asynchronously after they have been ingested and normalised by the Usage Ingestion & Mediation domain.

**Flow:**

```
Normalised Usage Event (from usage-ingestion-mediation)
  → Deduplication (event_id check)
  → Jurisdiction Resolution (from Tax & Jurisdiction domain)
  → Product & Catalog Lookup (catalog_version_id from the event, not current)
  → Rating Rule Application (versioned rating rules)
  → Bill-Cycle Accumulation (write to open bill cycle for the account)
  → Tax Category Assignment (not calculation — that is Billing's job)
  → Rated Charge Line written (rated_charges table)
  → Outbox event: rating.usage.rated.v1
```

**Critical rule:** The catalog version used for rating is the version **active at the time of usage occurrence** (`occurred_at`), not the current version. This must be preserved through mediation → rating → billing.

**Late and out-of-order usage:**
- Records arriving after bill cycle close are rated and accumulated to an adjustment charge, never silently dropped.
- Records more than 90 days old are routed to a manual review queue.

### 4. Hybrid Plans

Products with `charging_model = 'HYBRID'` declare in the Product Catalog which component follows which path:

```json
{
  "product_id": "...",
  "charging_model": "HYBRID",
  "hybrid_routing": {
    "base_subscription": "OFFLINE",
    "data_overage": "ONLINE",
    "roaming_wallet": "ONLINE"
  }
}
```

The rating-charging service reads `hybrid_routing` from the catalog version record at routing time. Hybrid logic lives in the catalog definition, **not** in rating code.

### 5. Both Paths Produce Evidence

Every OCS debit and every postpaid rated charge line must call the Evidence Ledger service and store the returned `evidence_id` on the rating record. No charge is considered complete without an `evidence_id`.

---

## Rejected Alternatives

| Alternative | Reason Rejected |
|---|---|
| Single shared rating engine for prepaid and postpaid | Cannot meet OCS latency targets while also handling high-volume offline batch rating. |
| Two completely separate microservices | Balance account ownership becomes ambiguous; cross-service balance reads add latency and consistency risk. |
| Use Temporal workflow for OCS path | Temporal adds orchestration overhead incompatible with sub-150ms OCS latency requirements; reserved for postpaid saga orchestration instead. |
| Generic rating rule engine configurable at runtime | Adds complexity without removing the need for the two separate execution paths. |

---

## Consequences

### Operational Impact
- Two separate Kafka consumer groups within `rating-charging`: one for OCS command events, one for normalised usage events.
- OCS path requires a Redis-backed balance cache with database write-through for sub-millisecond balance reads.
- Postpaid path is horizontally scalable by subscriber partition; OCS path requires sticky partition routing by `subscriber_id` to avoid reservation conflicts.

### Security Impact
- Balance reads in OCS path must be transactionally consistent; snapshot isolation is insufficient. `SELECT FOR UPDATE` or optimistic locking with version column required.

### Migration Impact
- No existing charging code; this ADR defines the green-field path.
- Any future product that crosses the prepaid/postpaid boundary must be explicitly declared as HYBRID in the catalog.

---

## Implementation Rules

1. OCS code must never call the postpaid rating path, and vice versa.
2. No OCS balance debit may occur without a prior reservation record.
3. No rating result may reference the current catalog version; it must reference the `catalog_version_id` embedded in the usage event.
4. Every rated charge must have `evidence_id` populated before the outbox event is written.
5. Hybrid routing rules live in `catalogue.products.hybrid_routing` only — never in rating code.

---

## Definition of Done

- [ ] Prepaid: one end-to-end event reserves and debits a balance, producing a reservation record, a debit record, and an evidence_id.
- [ ] Postpaid: one normalised usage event rates and accumulates to an open bill cycle, producing a rated_charge record and an evidence_id.
- [ ] Hybrid: one hybrid product routes base subscription to offline path and overage to OCS path correctly.
- [ ] Duplicate OCS request with same `Idempotency-Key` produces one debit only.
- [ ] Timed-out reservation is auto-released by sweeper with evidence record.
- [ ] OCS latency target demonstrated under load test.
