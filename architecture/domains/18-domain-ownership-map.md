# ZoikoNex 18-Domain Ownership Map

This map converts the billing ecosystem guide into source-of-truth boundaries for build planning. A domain owns the truth listed under it. Other domains may reference that truth by ID, consume events, or call approved APIs, but they must not directly own or mutate it.

## Ownership Matrix

| # | Domain | Owns Source Of Truth For | Must Not Own |
|---|---|---|---|
| 1 | Identity & Tenancy | Tenants, brands, users, service accounts, credentials, sessions, authorization policy, security audit ingress. | Product definitions, invoices, payments, tax decisions, ledger entries. |
| 2 | Product Catalog | Versioned products, offers, bundles, eligibility, charge structures, tax category references, allowance definitions, catalog versions. | Runtime rating outcomes, invoices, payments, provisioning execution. |
| 3 | Customer & Account | Parties, customers, billing accounts, payer relationships, subscriber-account relationships, account hierarchy. | Network identities, catalog rules, invoice issuance, payment capture. |
| 4 | Order Management | Product order capture, order state, order decomposition, commercial acceptance, orchestration handoff. | Product rule ownership, provisioning provider state, payment settlement. |
| 5 | Provisioning & Inventory | Subscribed product inventory, SIM/eSIM/MSISDN/IMSI references, activation state, service lifecycle state. | Usage rating, invoice amounts, product catalog law. |
| 6 | Usage Ingestion & Mediation | Raw usage preservation, normalized usage records, deduplication, enrichment, validation, late/out-of-order usage handling. | Rating price decisions, tax decisions, invoice composition. |
| 7 | Rating & Charging | Billability, rating decisions, prepaid reservations, debits, allowance consumption, rated charge lines, catalog-version application. | Catalog authoring, invoice issuance, payment capture, tax rule ownership. |
| 8 | Tax & Jurisdiction | Jurisdiction resolution, tax provider routing, tax decisions, exemption validation, tax evidence, policy version used. | Product price ownership, invoice lifecycle, payment state. |
| 9 | Billing & Invoice | Bill cycles, invoice drafts, invoice issuance, receipts, credit notes, debit notes, statement rendering, invoice immutability. | Tax calculation ownership, payment rail state, ledger as finance truth. |
| 10 | Payments | Payment intents, authorization, capture, refund, chargeback, webhook reconciliation, payment token references, rail-specific state. | Raw card data, invoices, ledger postings, partner settlement truth. |
| 11 | Partner Settlement | Partner cost lineage, revenue share, commissions, wholesale charges, carrier settlement, partner statements, settlement disputes. | Retail invoice issuance, customer payment authorization, product catalog ownership. |
| 12 | Finance Fabric & Ledger | Ledger source data, journals, AR/AP exports, tax liability exports, revenue recognition source data, ERP integration outputs. | Operational usage records, product catalog law, payment gateway execution. |
| 13 | Evidence Ledger | Evidence IDs, evidence packs, cryptographic proof chains, immutable material-action records, audit-grade decision traceability. | Business decision ownership for catalog, tax, payment, or invoice outcomes. |
| 14 | Revenue Assurance | Completeness checks across usage, rating, billing, tax, payment, settlement, ledger, and evidence; leakage detection. | Original transaction ownership, financial edits, operational state mutation. |
| 15 | Dunning, Collections & Disputes | Dunning workflows, jurisdiction-sensitive notices, dispute cases, investigation outcomes, collections handoff, write-off workflow state. | Direct invoice mutation, tax recalculation ownership, customer payment capture. |
| 16 | Fraud & Risk | Fraud signals, risk scores, anomaly detection, abuse cases, recommended interventions, model/rule outcomes. | Direct suspension, refund approval, tax changes, ledger writes without workflow. |
| 17 | Integration & Ecosystem | Connector registry, provider credentials, external adapter contracts, webhooks, retries, DLQs, sandbox tests, provider health. | Core domain truth from external systems, scattered direct HTTP clients in business code. |
| 18 | Reporting & Regulatory | Class-C reporting datasets, regulatory exports, residency-aware reporting feeds, analytics projections, evidence pack presentation. | Source-of-truth transaction state, regulated raw data movement for convenience. |

## Cross-Domain Rules

1. A source-of-truth field belongs to exactly one domain.
2. Other domains store foreign IDs, denormalized read models, or event-derived projections only when explicitly needed.
3. Read models must declare their upstream source event or API.
4. Cross-domain synchronous reads use approved gRPC or REST APIs.
5. Cross-domain asynchronous propagation uses Kafka events with the standard envelope.
6. No domain may directly query another domain database.
7. No reporting store becomes a source of truth unless an ADR changes its class and ownership.

## Money Trace Ownership

The end-to-end money trace crosses domains in this order:

```text
Product Catalog
-> Order Management
-> Provisioning & Inventory
-> Usage Ingestion & Mediation
-> Rating & Charging
-> Tax & Jurisdiction
-> Billing & Invoice
-> Payments
-> Partner Settlement
-> Finance Fabric & Ledger
-> Evidence Ledger
-> Revenue Assurance
```

Every monetary outcome must be traceable through these boundaries with IDs, event IDs, policy versions, catalog versions, and evidence IDs.

## Required Domain Build Instructions

Each domain build instruction must define:

1. Owned aggregates and value objects.
2. Owned tables and schema names.
3. External APIs and internal gRPC contracts.
4. Published and consumed events.
5. Idempotency keys and duplicate-write protection.
6. Tenant, brand, jurisdiction, currency, language, and residency behavior.
7. Evidence rules.
8. Reconciliation and revenue assurance checks.
9. Adapter dependencies.
10. SLOs and fitness functions.
