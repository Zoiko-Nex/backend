# ZN-ADR-009 — Source-of-Truth Ownership Enforcement

| Field            | Value                                                        |
|------------------|--------------------------------------------------------------|
| **ADR ID**       | ZN-ADR-009                                                   |
| **Title**        | Source-of-Truth Ownership Enforcement                        |
| **Status**       | Accepted                                                     |
| **Date**         | 2026-06-12                                                   |
| **Deciders**     | Global CTO, Chief Architect, Backend Lead, Data Architect    |
| **Priority**     | P0 — Hard Gate                                               |
| **Supersedes**   | Informal guidance in `18-domain-ownership-map.md`            |

---

## Context

The 18-domain ownership map (`architecture/domains/18-domain-ownership-map.md`) declares which domain owns which truth. However, declaration without enforcement is not architecture — it is aspiration.

Without a binding enforcement mechanism, two failure modes are likely:

1. **Phantom ownership:** Two services both believe they own a truth (e.g., customer balance or invoice status), leading to split-brain state.
2. **Convenience writes:** A developer in the Billing service queries the customer database directly or writes to a provisioning table "just to avoid an API call," breaking isolation silently.

This ADR converts the ownership map into CI-enforceable rules.

---

## Decision

### 1. Table-Level Ownership Matrix

Every PostgreSQL table in ZoikoNex is tagged with its owning domain via a SQL comment applied in the creating migration:

```sql
COMMENT ON TABLE billing.invoices IS
  'owner:billing-invoice | class:A | data_residency:required';
```

The comment format is:
```
owner:<service-directory-name> | class:<A|B|C> | data_residency:<required|optional>
```

This comment is machine-readable and checked by CI.

### 2. Cross-Domain Write Ban

**No service may write to a table it does not own.**

The ownership check is enforced at two levels:

**Level 1 — Import path analysis (static, fast):**
`scripts/ci/check-cross-domain-ownership.sh` parses Go import paths. If a repository package from service `billing-invoice` imports a domain package from `customer-account`, CI fails.

```bash
# Pseudo-logic:
for each service directory:
  for each .go file:
    if imports internal/domain/* from a different service:
      FAIL "Cross-domain domain import detected: {file} imports {foreign_package}"
```

**Level 2 — SQL schema analysis (migration-time):**
`scripts/ci/check-schema-ownership.sh` parses migration files. If a migration file in service A contains `INSERT INTO`, `UPDATE`, `DELETE FROM`, or `CREATE TABLE` targeting a schema owned by service B, CI fails.

Schema-to-service mapping is declared in `architecture/schema-ownership.yaml`.

### 3. Schema Ownership Registry

```yaml
# architecture/schema-ownership.yaml
schemas:
  identity:     identity-tenancy
  tenancy:      identity-tenancy
  customer:     customer-account
  catalogue:    product-catalogue-commercial
  ordering:     order-management-provisioning
  provisioning: order-management-provisioning
  kyc:          custmr-lfc-kyc
  usage:        usage-ingestion-mediation
  rating:       rating-charging
  tax:          tax-jurisdiction
  billing:      billing-invoice
  payments:     payments
  settlement:   partner-settlement
  finance:      finance-fabric-ledger
  evidence:     evidence-ledger
  assurance:    revenue-assurance
  fraud:        fraud-risk
  integration:  integration-ecosystem
  reporting:    reporting-regulatory
  dunning:      dunning-collections-disputes
```

### 4. Approved Cross-Domain Access Patterns

The only permitted cross-domain data flows are:

| Pattern | Approved Method | Prohibited Method |
|---|---|---|
| Read another domain's current state | Call the owning service's versioned gRPC or REST API | Direct SQL query to foreign schema |
| React to another domain's state change | Consume the owning service's Kafka event | Polling foreign tables |
| Cache a foreign reference for local join | Store only the foreign primary key (UUID reference) | Copy full records into local tables and update them |

### 5. Violation Response

| Violation Type | CI Response | Resolution |
|---|---|---|
| Cross-domain Go import | PR blocked — must refactor to API call | Extract to usecase with API client |
| Cross-domain SQL write in migration | PR blocked — migration must be deleted | Move write to owning service |
| Cross-domain SQL write discovered at runtime | Alerting + incident | Emergency hot-fix + ADR review |

---

## Domain Source-of-Truth Matrix

| Truth | Owning Domain | Owning Service |
|---|---|---|
| Tenant, brand, user, credential, session | Identity & Tenancy | `identity-tenancy` |
| Party, customer, billing account, payer relationship | Customer & Account | `customer-account` |
| Versioned product, offer, pricing rule, catalog version | Product Catalog | `product-catalogue-commercial` |
| Order state, order decomposition | Order Management | `order-management-provisioning` |
| Subscribed inventory, SIM/eSIM/MSISDN lifecycle | Provisioning & Inventory | `order-management-provisioning` |
| KYC case, lifecycle event | Customer Lifecycle & KYC | `custmr-lfc-kyc` |
| Raw usage, normalised usage, suspense | Usage Ingestion | `usage-ingestion-mediation` |
| Balance account, reservation, rated charge, bill-cycle accumulation | Rating & Charging | `rating-charging` |
| Jurisdiction policy, tax decision, tax evidence | Tax & Jurisdiction | `tax-jurisdiction` |
| Bill cycle, invoice, credit/debit note | Billing & Invoice | `billing-invoice` |
| Payment intent, auth, capture, refund, chargeback | Payments | `payments` |
| Partner cost, revenue share, settlement | Partner Settlement | `partner-settlement` |
| Journal entry, ledger line, AR/AP export | Finance Fabric & Ledger | `finance-fabric-ledger` |
| Evidence record, cryptographic proof chain | Evidence Ledger | `evidence-ledger` |
| Leakage case, reconciliation run | Revenue Assurance | `revenue-assurance` |
| Fraud signal, risk score, abuse case | Fraud & Risk | `fraud-risk` |
| Connector registry, adapter contracts, DLQs | Integration Ecosystem | `integration-ecosystem` |
| Regulatory export, reporting dataset | Reporting & Regulatory | `reporting-regulatory` |
| Dunning workflow, dispute case, write-off state | Dunning & Collections | `dunning-collections-disputes` |

---

## Rejected Alternatives

| Alternative | Reason Rejected |
|---|---|
| Trust-based developer discipline | Does not scale; cross-domain writes have already been observed in early development. |
| Service mesh policy (Istio) blocking cross-service DB access | Effective but requires per-service DB credential scoping which adds operational complexity without static analysis benefits. |
| Separate physical databases per service from day one | Ideal long-term; deferred because existing services share a development Postgres instance. The CI check enforces logical ownership until physical separation is complete. |

---

## Consequences

### Operational Impact
- `architecture/schema-ownership.yaml` must be updated whenever a new domain is added.
- CI pipeline time increases by the duration of the two check scripts (expected < 30 seconds).

### Migration Impact
- Existing migrations must be audited to confirm no cross-schema writes exist. (Known clean as of 2026-06-12.)

---

## Implementation Rules

1. Every `CREATE TABLE` migration must include a `COMMENT ON TABLE` with the ownership tag.
2. `architecture/schema-ownership.yaml` must be updated in the same PR as a new service's first migration.
3. CI `check-cross-domain-ownership.sh` runs on every PR to a `services/` directory.
4. CI `check-schema-ownership.sh` runs on every PR containing `.sql` files.
5. Exceptions require a new ADR or an explicit note in `architecture/schema-ownership.yaml` with justification.

---

## Definition of Done

- [ ] `architecture/schema-ownership.yaml` published with all 18+ domains.
- [ ] Every existing migration file has `COMMENT ON TABLE` ownership tag.
- [ ] `check-cross-domain-ownership.sh` runs in CI and blocks cross-domain Go imports.
- [ ] `check-schema-ownership.sh` runs in CI and blocks cross-schema SQL writes.
- [ ] Registry updated to track this ADR.
