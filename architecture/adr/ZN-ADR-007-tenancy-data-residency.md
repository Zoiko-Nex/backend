# ZN-ADR-007 — Tenancy and Data Residency Model

| Field            | Value                                                        |
|------------------|--------------------------------------------------------------|
| **ADR ID**       | ZN-ADR-007                                                   |
| **Title**        | Tenancy and Data Residency Model                             |
| **Status**       | Accepted                                                     |
| **Date**         | 2026-06-12                                                   |
| **Deciders**     | Global CTO, Chief Architect, Backend Lead, Data Architect    |
| **Priority**     | P0 — Hard Gate                                               |
| **Supersedes**   | (none — first formal tenancy/residency ADR)                  |

---

## Context

ZoikoNex must serve multi-tenant MVNE/MVNO operators, each of which may operate multiple brands across multiple jurisdictions. Regulatory frameworks in North America, the EU (GDPR), the UK, Africa, and the Caribbean impose strict data-residency obligations: customer, billing, and financial records must be stored and processed in their declared jurisdiction.

The existing Identity & Tenancy service uses `tenant_id` as a logical row-level discriminator, but there is no infrastructure-level enforcement preventing a row belonging to a Canadian tenant being written to a US-hosted database, or a developer accidentally joining across tenant contexts.

A logical `tenant_id` column is necessary but not sufficient. Without infrastructure-level residency enforcement, ZoikoNex cannot make binding residency representations to enterprise buyers, regulators, or privacy auditors.

---

## Decision

### 1. Residency Region Boundary

The primary data-residency boundary is the **PostgreSQL database instance**, not the schema or a logical column.

Each declared residency region maps to its own PostgreSQL cluster (or RDS instance). At minimum the following regions are planned:

| Region Code    | Description                            |
|----------------|----------------------------------------|
| `us-east-1`    | United States (primary)                |
| `ca-central-1` | Canada                                 |
| `eu-west-2`    | United Kingdom / Ireland               |
| `eu-central-1` | EU (GDPR primary)                      |
| `af-south-1`   | Africa (West Africa hub)               |
| `ap-southeast-1` | Asia Pacific                         |
| `la-east-1`    | Latin America / Caribbean              |

Each service that stores regulated data maintains a **connection pool per region** and routes writes using the `data_residency_region` value resolved at request time.

### 2. Row-Level Partitioning

Every tenant-scoped table carries three mandatory partitioning columns:

```sql
tenant_id             UUID NOT NULL,
brand_id              UUID NOT NULL,
data_residency_region VARCHAR(50) NOT NULL
```

`data_residency_region` is resolved from the tenant configuration at onboarding time and stored alongside the tenant record in Identity & Tenancy. All downstream services copy it from the request context — it is never inferred at write time.

### 3. Cross-Region Write Rejection

Infrastructure-level enforcement:

- The PostgreSQL connection string for each region is sourced from HashiCorp Vault with a region-scoped secret path: `secret/zoikonex/{region}/postgres`.
- Application code resolves the target connection from `data_residency_region`; it cannot access a connection for a different region within the same request context.
- A Vault policy denies any service account from reading more than one region's credentials per service deployment unit.
- Developer workstations and CI environments use a single-region local database. Cross-region writes are structurally impossible in those environments.

No developer may override the region routing with a flag, environment variable, or compile-time constant. Override is only possible through an approved infrastructure change.

### 4. Row-Level Security (Defense-in-Depth)

In addition to connection-level isolation, all PostgreSQL schemas implement Row-Level Security (RLS) policies:

```sql
ALTER TABLE <schema>.<table> ENABLE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON <schema>.<table>
    USING (tenant_id = current_setting('app.current_tenant_id')::uuid);
```

The application sets `app.current_tenant_id` from the validated `X-Tenant-Id` header before any query executes. The setting is scoped to the transaction.

### 5. Per-Tenant Restore Isolation

Backup and restore procedures must target individual tenant datasets, not whole-database restores. Each restore operation must:

1. Restore to an isolated scratch instance.
2. Verify that only rows where `tenant_id = <target>` are present.
3. Pass ledger continuity, evidence chain, and permission checks before promotion.

---

## Rejected Alternatives

| Alternative | Reason Rejected |
|---|---|
| Single shared database with `tenant_id` filtering only | Insufficient for legal residency representations; developer error risk; no blast-radius control on restore. |
| PostgreSQL schema-per-tenant | Operational scaling ceiling (Postgres max schemas); migrations complexity; schema proliferation. |
| Application-level sharding with a routing table | Adds complex middleware; routing bugs can silently misplace records; no infrastructure enforcement. |
| Cloud-native multi-region replication | Read replicas do not prevent writes landing in the wrong primary region. |

---

## Consequences

### Operational Impact
- Database provisioning must be automated per region; manual provisioning is not viable at scale.
- Migration tooling (`golang-migrate` or `goose`) must support per-region execution targets.
- Connection pool management adds operational complexity; a connection router component is required.

### Cost Impact
- N separate database clusters per region increases infrastructure cost. This is a compliance cost, not an engineering choice.

### Security Impact
- Vault policy audit trail must be maintained. Key rotation affects all services simultaneously; a key-rotation runbook is required.

### Migration Impact
- All existing services that currently accept a single `DATABASE_URL` must be updated to a `DatabaseRouter` interface that resolves connection by region.
- Existing rows in development databases must be back-filled with `data_residency_region` before production launch.

### Team Responsibilities
- Platform Engineering: connection router, Vault policies, per-region provisioning automation.
- Backend Engineering: update all service configs and repository layers to use `DatabaseRouter`.
- Data Architect: validate RLS policies before production promotion.

---

## Implementation Rules

1. All new tables must include `tenant_id UUID NOT NULL`, `brand_id UUID NOT NULL`, `data_residency_region VARCHAR(50) NOT NULL`.
2. All SQL queries on tenant-scoped tables must include `tenant_id = $n` as an explicit predicate.
3. No service may construct a database connection string at runtime from user-supplied input.
4. The `DatabaseRouter` interface is the only approved way to obtain a DB connection in usecase or repository code.
5. RLS policies must be applied in the same migration that creates the table.
6. CI must run `scripts/ci/check-tenant-filter.sh` on every pull request touching a service with tenant-scoped tables.

---

## Definition of Done

- [ ] One residency region stood up end-to-end (connection, migration, RLS, application routing).
- [ ] Cross-region write attempt rejected at infrastructure level (demonstrated in integration test).
- [ ] Per-tenant restore drill passes: restore one tenant, verify others unaffected, ledger and evidence intact.
- [ ] `DatabaseRouter` interface implemented and adopted by Identity & Tenancy service.
- [ ] CI tenant-filter check active and blocking on violation.
- [ ] Vault policy per region documented and reviewed.
