# ZN-ADR-018: Standards for High-Density & Secure API Delivery

## Status
Accepted (2026-06-23)

## Context
ZoikoNex is a multi-service monorepo where each domain owns its own source of truth. Historically, some services directly serialized internal domain aggregates or repository entities to the public API. 

This created three critical risks:
1.  **Security Risk**: Direct struct exposure leads to "Class A" metadata leakage (e.g., internal TaxDecisionIDs, LedgerEntryIDs, CausationIDs).
2.  **Performance Risk**: Standard JSON reflection and unoptimized slice growth (append doublings) created significant GC pressure on high-velocity paths (e.g., mediation and invoicing).
3.  **Inconsistency**: Without a delivery standard, the security posture of the platform was only as strong as its weakest domain mapper.

## Decision
We will adopt a "Lean-API" delivery mandate for all Tier-1 monetization services. This is defined by a three-tier (plus regulatory) field classification and four mandatory implementation rules.

### 1. Three-Tier (Plus Regulatory) Field Classification
All fields in public DTOs must be classified and handled as follows:

*   **Value (Status/ID)**: Standard primitives or enums. Copied directly.
*   **Pointer (Optional Metadata)**: Optional or repetitive strings. Must use `*string` (or Pointer-of-Primitive) to distinguish between "Empty" and "Not Provided" (ZN-ADR-011 compliance).
*   **Never (Internal-Only)**: PII seeds, Provider Credentials, Trace IDs (`CausationID`, `TraceID`), or Evidence IDs. These must **NEVER** have a public JSON tag.
*   **Conditional-by-Jurisdiction**: Regulatory or payment metadata (e.g., partial card data) that is legally required in specific jurisdictions but forbidden in others. Mappers MUST verify tenant/regional context before inclusion.

### 2. The Four Implementation Rules

1.  **Explicit Zero-Reflection Mappers**: Domain-to-DTO conversion must be performed by static mappers. Direct serialization of cross-layer models (domain/repo) is prohibited.
2.  **Machine-Verified Denylist**: Any service handling financial or PII data must implement a `MapperTest` that populates a domain object with sensitive data and asserts its physical absence from the marshaled JSON.
3.  **Slice Pre-allocation**: Collection mappers must pre-allocate slices using `make([]T, 0, len(items))` to eliminate memory churn at scale.
4.  **Pooled Gzip Compression**: Responses over 1KB or containing high structural repetition (e.g., line items) must use `sync.Pool` based Gzip compression and prevent proxy buffering with `X-Accel-Buffering: no`.

## Consequences

*   **Security Audits**: Auditing API surface security becomes a matter of checking mappers and denylist tests, not scanning every domain struct.
*   **API Performance**: Reduced GC pressure and 90% bandwidth reduction on text-heavy payloads.
*   **Onboarding**: New engineers have a "North Star" for delivery, preventing architectural regression.
*   **Developer Overhead**: Requires more boilerplate per domain. Internal-only "Ops" or "Support" endpoints are exempt from the full denylist/compression mandate to optimize development speed for non-public paths.
