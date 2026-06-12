# ZN-ADR-012 — Evidence Ledger Cryptography

| Field            | Value                                                              |
|------------------|--------------------------------------------------------------------|
| **ADR ID**       | ZN-ADR-012                                                         |
| **Title**        | Evidence Ledger Cryptography                                       |
| **Status**       | Accepted                                                           |
| **Date**         | 2026-06-12                                                         |
| **Deciders**     | Global CTO, Chief Architect, Security, Platform Engineering        |
| **Priority**     | P0 — Hard Gate                                                     |
| **Supersedes**   | (none — first formal evidence ledger specification)                |

---

## Context

The ZoikoNex architecture references an "Evidence Ledger" across many domains. Every domain action that produces financial, legal, or compliance truth is supposed to record an `evidence_id`. However, until this ADR, the Evidence Ledger was a named concept without a cryptographic specification.

A "ledger table" without tamper detection is not defensible as evidence. If a regulator, auditor, or dispute arbitrator questions a historical charge, ZoikoNex must be able to prove:

1. The record was written at a specific time.
2. The record has not been modified since it was written.
3. The chain of records is continuous — no record has been silently deleted.
4. The signing authority is traceable to a managed key in a hardware-backed KMS.

Without cryptographic guarantees, "evidence" is just a database record that any sufficiently privileged operator could alter.

---

## Decision

### 1. Evidence Ledger as an Independent Service

The Evidence Ledger (`services/evidence-ledger`) is a standalone service with its own PostgreSQL database. It is not a shared table inside another service's schema.

The service exposes three operations only:
- `POST /v1/evidence` — append a new evidence record (no update, no delete).
- `GET /v1/evidence/{id}` — retrieve an evidence record with its signature.
- `GET /v1/evidence/{id}/verify` — verify the cryptographic integrity of a specific record.
- `GET /v1/evidence/chain/verify` — verify chain continuity across a range of sequence numbers.

No other service has write access to the `evidence.records` table.

### 2. Evidence Record Schema

```sql
CREATE SCHEMA IF NOT EXISTS evidence;

CREATE TABLE evidence.records (
    -- Identity
    evidence_id         UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id           UUID        NOT NULL,
    brand_id            UUID        NOT NULL,
    chain_sequence      BIGSERIAL   NOT NULL UNIQUE,  -- monotonic, gapless

    -- Source reference
    aggregate_type      VARCHAR(100) NOT NULL,  -- e.g. 'Invoice', 'Payment', 'RatedCharge'
    aggregate_id        UUID         NOT NULL,
    producer_service    VARCHAR(100) NOT NULL,
    event_id            UUID,                   -- originating event_id if applicable

    -- Context
    occurred_at         TIMESTAMPTZ  NOT NULL,
    recorded_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    jurisdiction_code   VARCHAR(50),
    data_residency_region VARCHAR(50) NOT NULL,
    correlation_id      UUID,
    causation_id        UUID,
    policy_version_id   VARCHAR(100),

    -- Payload
    payload_json        JSONB        NOT NULL,

    -- Cryptographic chain
    payload_hash        CHAR(64)     NOT NULL,  -- SHA-256 hex of payload_json (canonical JSON)
    previous_hash       CHAR(64)     NOT NULL,  -- payload_hash of record at chain_sequence - 1; '0'*64 for first record
    merkle_root         CHAR(64),               -- Merkle root of current batch (populated by batch anchor job)

    -- KMS/HSM signature
    signing_key_id      VARCHAR(255) NOT NULL,  -- KMS key ARN or Vault key path
    signing_algorithm   VARCHAR(50)  NOT NULL DEFAULT 'RSASSA_PKCS1_V1_5_SHA_256',
    signature           TEXT         NOT NULL,  -- Base64-encoded signature over (payload_hash || previous_hash || chain_sequence::text)

    -- Immutability guard
    CONSTRAINT evidence_records_no_update CHECK (true)  -- enforced at application layer; no UPDATE path exists
);

COMMENT ON TABLE evidence.records IS
    'owner:evidence-ledger | class:A | data_residency:required';

-- The chain_sequence index enables fast chain traversal and gap detection
CREATE UNIQUE INDEX idx_evidence_chain_seq    ON evidence.records (chain_sequence);
CREATE INDEX        idx_evidence_tenant       ON evidence.records (tenant_id, recorded_at DESC);
CREATE INDEX        idx_evidence_aggregate    ON evidence.records (aggregate_type, aggregate_id);
```

### 3. Cryptographic Construction

**Payload Hash:**

```
payload_hash = SHA-256( canonical_json(payload_json) )
```

Canonical JSON is produced by marshalling `payload_json` with keys sorted lexicographically and no whitespace (RFC 8785 / JCS). This ensures the hash is deterministic regardless of JSON library.

**Chain Hash (previous_hash):**

The `previous_hash` of record N is the `payload_hash` of record N-1. The genesis record (chain_sequence = 1) uses `previous_hash = "0000...0000"` (64 hex zeros).

This links records into a hash chain: altering any record invalidates the `previous_hash` of all subsequent records.

**Signature:**

The signing input is:
```
signing_input = payload_hash || "|" || previous_hash || "|" || chain_sequence_as_decimal_string
```

The signature is computed by the KMS/HSM using the key identified by `signing_key_id`. The result is stored as Base64.

**Verification:**
1. Recompute `payload_hash` from stored `payload_json`.
2. Compare with stored `payload_hash`. If different → TAMPERED.
3. Fetch record at `chain_sequence - 1`; compare its `payload_hash` with stored `previous_hash`. If different → CHAIN_BREAK.
4. Verify signature using the public key associated with `signing_key_id` from KMS. If invalid → SIGNATURE_INVALID.

### 4. KMS / HSM Integration

**Technology:** AWS KMS (default; switchable per region via configuration).

Key hierarchy:
```
AWS KMS Master Key (per region)
  └─ Evidence Signing Key (rotated annually)
       └─ signing_key_id stored on each record
```

Key rotation:
- New key version is created; old key version remains active for verification only.
- New records use the new `signing_key_id`.
- Historical records remain verifiable using the old key version.
- The Evidence Ledger service resolves the public key from KMS using `signing_key_id` at verification time.

### 5. Merkle Anchoring (Batch)

A scheduled job (every 15 minutes) computes a Merkle root over all evidence records written since the last anchor. The Merkle root is:
1. Stored in `merkle_root` on each record in the batch.
2. Published to an immutable anchor log (e.g., an append-only S3 object or a public blockchain timestamp service).

This provides an external verification point that cannot be altered even if the ZoikoNex database is compromised.

### 6. No-Update, No-Delete Enforcement

Enforcement is layered:

| Layer | Mechanism |
|---|---|
| Application | `POST /v1/evidence` is the only write path; no `PUT`, `PATCH`, `DELETE` endpoints exist. |
| PostgreSQL role | The service's database user has `INSERT` permission only; `UPDATE` and `DELETE` are not granted. |
| PostgreSQL trigger | An `AFTER UPDATE OR DELETE` trigger raises an exception, catching any attempt through maintenance tooling. |
| Audit log | Any login to the evidence database by a super-user is logged and alerted. |

### 7. Evidence ID Propagation

Every financial or compliance event across all 18 domains must carry an `evidence_id`. The pattern:

```go
// In usecase — after state change and before outbox write:
evidenceResp, err := evidenceClient.Append(ctx, &evidence.AppendRequest{
    AggregateType:  "Invoice",
    AggregateID:    invoice.InvoiceID,
    ProducerService: "billing-invoice",
    OccurredAt:     invoice.IssuedAt,
    Payload:        invoiceEvidencePayload,
})
invoice.EvidenceID = evidenceResp.EvidenceID

// Then write invoice update + outbox in single transaction
```

---

## Rejected Alternatives

| Alternative | Reason Rejected |
|---|---|
| Shared evidence table inside each domain service | No cross-service chain continuity; each domain can tamper with its own records. |
| Blockchain (public ledger) only | Adds external dependency and latency; not required when KMS-backed signing + hash chain achieves the same tamper-evidence. |
| Postgres-native logical replication as evidence | Replication logs are operational, not audit-grade; they can be purged by the operator. |
| No cryptographic verification (just append-only) | Append-only without hash chain does not detect silent record modification. |

---

## Consequences

### Operational Impact
- KMS key management adds operational overhead; key rotation runbook required.
- Evidence Ledger is a critical path dependency for all financial events; it must be highly available (multi-AZ).
- Chain sequence must be monotonically gapless; distributed writes require a sequence lock or serialised write path.

### Security Impact
- The evidence database service user must have the most restricted permissions of any service in the platform.
- Any super-user access to the evidence database is a high-severity alert.

---

## Implementation Rules

1. No service may write directly to `evidence.records`; all evidence writes go through the Evidence Ledger API.
2. Every `POST /v1/evidence` request must include `aggregate_type`, `aggregate_id`, `producer_service`, `occurred_at`, and `payload`.
3. `evidence_id` must be stored on every financial record before the outbox event is written.
4. The chain sequence lock must prevent concurrent inserts from producing duplicate sequence numbers.
5. `payload_hash` must be computed over canonical JSON (keys sorted, no whitespace).

---

## Definition of Done

- [ ] `services/evidence-ledger/` scaffold with `evidence.records` schema and no-update trigger.
- [ ] Append endpoint hashes payload, links `previous_hash`, calls KMS for signature.
- [ ] Verify endpoint recomputes hash and validates KMS signature.
- [ ] Chain verify endpoint detects a tampered row and returns `TAMPERED` status.
- [ ] Chain verify endpoint detects a deleted row and returns `CHAIN_BREAK` status.
- [ ] Key rotation test: old records verifiable with old key, new records verifiable with new key.
- [ ] Merkle batch job runs and populates `merkle_root` on records.
- [ ] Evidence Ledger database user verified to have `INSERT` only (no `UPDATE`/`DELETE`).
