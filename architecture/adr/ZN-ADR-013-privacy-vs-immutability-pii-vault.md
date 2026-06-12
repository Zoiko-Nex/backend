# ZN-ADR-013 — Privacy vs. Immutability: PII Vault and Crypto-Shredding

| Field            | Value                                                              |
|------------------|--------------------------------------------------------------------|
| **ADR ID**       | ZN-ADR-013                                                         |
| **Title**        | Privacy vs. Immutability: PII Vault and Crypto-Shredding           |
| **Status**       | Accepted                                                           |
| **Date**         | 2026-06-12                                                         |
| **Deciders**     | Global CTO, Chief Architect, Data Protection Officer, Security     |
| **Priority**     | P0 — Hard Gate                                                     |
| **Supersedes**   | (none — first formal privacy/immutability resolution ADR)          |

---

## Context

ZoikoNex must simultaneously satisfy two obligations that appear to conflict:

**Obligation 1 — Immutability.** Financial records (invoices, payments, ledger entries, evidence records) are append-only. They must be preserved for audit, regulatory inspection, and dispute resolution. They must be cryptographically verifiable. Hard delete is prohibited.

**Obligation 2 — Privacy.** GDPR (EU/UK), PIPEDA (Canada), Jamaica's Data Protection Act, and similar regulations grant data subjects the right to erasure of their personal data. ZoikoNex must be able to comply with a valid erasure request without destroying financial evidence.

The naive resolution — "we can't delete because it's a financial record" — is legally untenable in GDPR-covered jurisdictions. The naive alternative — "we'll delete the record" — destroys auditability. This ADR resolves the conflict through PII vaulting, tokenisation, and per-subject crypto-shredding.

---

## Decision

### 1. Core Principle: Separate PII from Financial Fact

PII and financial fact are stored separately. The financial record retains a pseudonymous token. The PII is held in the vault keyed by a per-subject encryption key. Erasure = key destruction (crypto-shredding).

```
Financial Record (immutable, append-only):
  customer_pii_token: "tok_9f3a..."   ← opaque token, not PII
  amount_minor_units: 1999
  currency_code: "USD"
  ...

PII Vault (encrypted per subject):
  token:  "tok_9f3a..."
  name:   AES-256-GCM( "Jane Smith",  key=dek_{subject_id} )
  email:  AES-256-GCM( "j@example.com", key=dek_{subject_id} )
  dob:    AES-256-GCM( "1985-03-12",  key=dek_{subject_id} )
```

After crypto-shredding (deleting `dek_{subject_id}`), the PII vault entries become ciphertext that cannot be decrypted. The financial record, its hash chain, and its cryptographic signature remain intact and verifiable.

### 2. PII Vault Service

The PII Vault is implemented within the `services/identity-tenancy` service (identity is the natural owner of PII). It exposes:

- `POST /v1/pii/store` — stores PII fields, returns a `pii_token`.
- `GET /v1/pii/{token}` — retrieves decrypted PII fields (requires consent scope).
- `DELETE /v1/pii/{token}` — crypto-shreds the subject's DEK; all PII for that token becomes unreadable.
- `GET /v1/pii/{token}/status` — returns `ACTIVE` or `SHREDDED`.

The vault uses envelope encryption:

```
Data Encryption Key (DEK) — AES-256 — unique per data subject
  Generated at: first PII store for the subject
  Stored as:    KMS-encrypted ciphertext alongside the vault record
  Referenced by: pii_token → subject_id → DEK ciphertext

PII Fields — encrypted with DEK using AES-256-GCM
  Stored as:    base64(nonce) + base64(ciphertext)
```

Crypto-shredding destroys the DEK. Without the DEK, the AES-encrypted PII fields are computationally unrecoverable. The token remains in place; it simply resolves to undecryptable ciphertext.

### 3. PII Classification

Fields that must be vaulted (never stored as plaintext in financial or operational tables):

| Field | Classification |
|---|---|
| Full name (first, middle, last, legal) | Personal Data |
| Date of birth | Sensitive Personal Data |
| National ID / Passport / Driving licence number | Sensitive Personal Data |
| Email address | Personal Data |
| Mobile / phone number | Personal Data |
| Physical address | Personal Data |
| KYC document images (storage reference) | Sensitive Personal Data |
| IP addresses (where linked to identity) | Personal Data |
| Device identifiers linked to identity | Personal Data |

Fields that are **not** PII and remain in domain tables:

| Field | Reason |
|---|---|
| `customer_id` (UUID) | Pseudonymous reference — not inherently identifying |
| `account_number` | Commercial reference, not personal data |
| `tenant_id`, `brand_id` | Organisation identifiers |
| `MSISDN`, `IMSI` | Network identifiers — jurisdiction-specific treatment; consult DPO |

### 4. Tokenisation in Domain Tables

Domain tables do not store raw PII. They store `pii_token` references:

```sql
-- customer.parties — revised
CREATE TABLE customer.parties (
    party_id        UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id       UUID NOT NULL,
    brand_id        UUID NOT NULL,
    party_type      VARCHAR(50) NOT NULL,
    pii_token       UUID NOT NULL,          -- ← reference to PII vault, not raw PII
    -- first_name, last_name, date_of_birth, legal_name REMOVED from this table
    status          VARCHAR(50) NOT NULL DEFAULT 'ACTIVE',
    ...
);
```

When a service needs to display or process PII, it:
1. Reads `pii_token` from the domain record.
2. Calls `GET /v1/pii/{token}` on the Identity & Tenancy service.
3. Uses the decrypted values in-memory only; does not persist them back to any domain table.

### 5. Erasure Workflow

When a valid right-to-erasure request is received:

```
1. Identity & Tenancy receives DELETE /v1/subjects/{subject_id}/erasure
2. Check: is the subject's financial data still within legal retention period?
   - If YES for some records: erasure applies to PII only; financial records retain their tokens.
   - If NO (all past retention): proceed to full erasure.
3. Crypto-shred the DEK for the subject (DELETE from KMS).
4. Update vault records: status = 'SHREDDED', decrypted_at = NOW().
5. Publish event: identity.subject.erased.v1
6. Evidence Ledger records the erasure action (the action itself is evidence).
7. All domain services listening to the event update their local status to reflect erasure.
```

The financial records remain intact. The evidence hash chain remains intact. The PII is gone.

### 6. MSISDN and Network Identifiers

MSISDN, IMSI, and ICCID are network identifiers with jurisdiction-specific PII treatment:
- In the EU/UK: treated as personal data; must be vaulted.
- In most other jurisdictions: treated as network references; may remain in domain tables.

The jurisdiction policy service declares the PII classification of network identifiers per jurisdiction. Services query this at write time and vault accordingly.

### 7. Audit and Consent

Every PII vault read is logged with:
- Requesting service identity
- Purpose (consent scope: `billing`, `kyc`, `dispute`, `regulatory`)
- `correlation_id`
- Timestamp

PII is only returned if the requesting service presents a valid consent scope. Billing is permitted to read name and address for invoice rendering. A fraud engine is not permitted to read date of birth without an elevated consent scope.

### 8. Data Residency and Vault

The PII vault records are subject to the same data residency rules as all other tenant data (ZN-ADR-007). The vault shard for a tenant is co-located with the tenant's residency region.

---

## Rejected Alternatives

| Alternative | Reason Rejected |
|---|---|
| Hard delete financial records on erasure | Destroys audit trail; illegal under financial record retention laws. |
| Pseudonymisation by UUID alone (without encryption) | UUID is pseudonymous but the mapping table can always be re-linked; does not satisfy GDPR erasure. |
| Separate "erasure flag" on financial records | Flag can be ignored or circumvented; does not render PII unreadable. |
| Field-level encryption without vault | Complex key management; no central erasure point. Vault centralises the key destruction operation. |
| Storing PII in financial tables and anonymising on request | Re-anonymisation is error-prone; misses fields; not cryptographically verifiable. |

---

## Consequences

### Operational Impact
- PII Vault is a high-availability dependency; its unavailability degrades invoice rendering and customer portal display.
- KMS key management for DEKs adds operational overhead.
- Erasure requests must have a documented SLA (GDPR: typically 30 days from valid request).

### Migration Impact
- `customer.parties` must be migrated: raw PII columns (`first_name`, `last_name`, `date_of_birth`, `legal_name`) must be moved to vault and replaced with `pii_token`.
- Migration must be coordinated with the Identity & Tenancy team.
- KYC document `storage_ref` must be reviewed; if S3 objects contain PII, they must be encrypted with subject-DEK and deleted on erasure.

### Security Impact
- KMS must be configured to log all DEK decrypt operations.
- DEK creation, encryption, and destruction are high-privilege operations requiring a dedicated KMS key policy.

---

## Implementation Rules

1. No domain table may store `first_name`, `last_name`, `date_of_birth`, `email`, `phone`, `address_line_*` or any ISO-classified personal data field as plaintext.
2. Every PII read must go through the PII Vault API with a declared consent scope.
3. Every PII vault read must be logged.
4. Erasure requests must be processed within the declared SLA; the system must support automated erasure workflows.
5. Jurisdiction policy must be consulted before deciding whether a network identifier (MSISDN/IMSI) is vaulted.
6. The Evidence Ledger must record the erasure action as evidence — the hash chain must be provable after erasure.

---

## Definition of Done

- [ ] PII Vault implemented in `identity-tenancy` with store, retrieve, and crypto-shred endpoints.
- [ ] `customer.parties` migrated: PII columns moved to vault, `pii_token` column added.
- [ ] Erasure test: subject's DEK destroyed; all PII fields return `SHREDDED`; invoice hash chain passes verification.
- [ ] PII vault audit log records every read operation with service identity and consent scope.
- [ ] Jurisdiction policy declares MSISDN/IMSI treatment for at least two test jurisdictions (EU, US).
- [ ] Consent scope enforcement: billing service can read name/address; a test service without billing scope is rejected.
