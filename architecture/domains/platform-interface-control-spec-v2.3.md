# ZOIKONEX v2.3 — API, EVENT & INTERFACE CONTROL SPECIFICATION
### Production Contract Authority for Platform Interfaces
**Tier-1 Telecom BSS | Regulator-Grade**

---

## 0. GOVERNANCE MANDATE
No API, event, webhook, or external integration may be implemented, modified, or deployed unless it conforms to this specification.
This document is the authoritative control layer governing all:
* Internal service interfaces
* External partner integrations
* Event contracts
* Webhook behaviors
* Schema evolution
* Interface security

It is binding across:
* Backend engineering
* Integration teams
* DevOps
* QA / testing
* Security
* Partner onboarding

---

## 1. PURPOSE & SCOPE
This specification defines the strict design principles, schemas, and semantics required to maintain integration consistency, regulatory defensibility, and reliability across the platform.
It applies to:
* All 18 ZoikoNex domains.
* All internal microservices (e.g., Identity & Tenancy, Billing, etc.).
* All external connectors (Tax, Payments, ILD, eSIM, VAS, etc.).

---

## 2. API GOVERNANCE STANDARD

### 2.1 API Style Rules
| Layer | Standard |
| :--- | :--- |
| **External APIs** | REST (JSON over HTTPS) |
| **Internal APIs** | REST or gRPC (performance-dependent) |
| **Async Communication** | Event-driven (Apache Kafka / stream) |

### 2.2 URI Design Rules
* **Base path:** `/v{version}/{resource}`
* **Nouns only (Pluralized):** Resources must always be represented by plural nouns.
* **Examples:**
  * `GET /v1/customers`
  * `POST /v1/orders`
  * `GET /v1/invoices`

### 2.3 Versioning Policy
* The major API version must be explicitly declared in the URI path (e.g., `/v1/`).
* **Breaking changes** require incrementing the major version and creating a new API path (e.g., `/v2/`).
* **Non-breaking changes** (e.g., adding optional fields) must be implemented as backward-compatible extensions.

### 2.4 Mandatory Headers
All API requests (and gRPC metadata where applicable) **MUST** include:

| Header Name | Type | Description | Mandatory |
| :--- | :--- | :--- | :--- |
| `Authorization` | `String` | Bearer token format: `Bearer <token>` | **Yes** |
| `X-Tenant-Id` | `UUID` | Unique identifier for the tenant context. | **Yes** |
| `X-Correlation-Id`| `UUID` | Trace identifier for request tracing. | **Yes** |
| `Idempotency-Key` | `UUID` | Key to ensure request idempotency. | Optional (Mandatory for mutating ops) |
| `X-Jurisdiction-Context` | `String` | Regional/jurisdictional context (e.g., US-NY, GB). | Optional |

### 2.5 Idempotency Rules
Idempotency is strictly required for the following operations:
* **Payments & Refunds**
* **Billing Adjustments**
* **Provisioning Operations**
* **Order & Transaction Creation**

#### Behavior:
* **Same Idempotency-Key → Same Response:** The server must store and return the exact same response for duplicate requests using the same key within a defined window.
* **Write Prevention:** Duplicate writes to the database must be blocked and return the initial cached result.

### 2.6 Pagination Standard
Offset-based query parameters:
`?page=1&page_size=50`

Or cursor-based query parameters (recommended for high-throughput or real-time event feeds):
`?cursor=abc123`

### 2.7 Filtering & Sorting
Use explicit query parameters for filters and sorting:
`?status=active&sort=created_at:desc`

---

## 3. GLOBAL ERROR STANDARD

### 3.1 Error Response Structure
All error payloads returned by internal or external gateway HTTP endpoints **MUST** adhere to the following JSON structure:

```json
{
  "code": "BILLING_INVOICE_NOT_FOUND",
  "message": "Invoice not found",
  "details": {},
  "correlation_id": "cor_123",
  "retryable": false
}
```

### 3.2 Error Categories
Errors must map to one of these standardized high-level categories:
* **Validation (`INVALID_INPUT`):** Provided parameters failed validation rules.
* **Auth (`UNAUTHORIZED`):** Missing or invalid tokens, scope violations.
* **Business (`INSUFFICIENT_BALANCE`):** Core business logic violation (e.g. balance checks).
* **System (`INTERNAL_ERROR`):** Databases, cache, or orchestration failures.
* **External (`PROVIDER_TIMEOUT`):** Partner gateway timeout or outage.

### 3.3 Retry Rules
Whether a client or downstream consumer should retry a failed operation depends on the error category:

| Error Category | Retryable | Rationale |
| :--- | :--- | :--- |
| **Validation** | No | Payload is incorrect; retrying with same payload yields same failure. |
| **Auth** | No | Token is expired or unauthorized; credentials must be refreshed first. |
| **External Timeout** | Yes | Transient partner gateway or network issue. |
| **System Transient**| Yes | Temporary lockups, connection pooling issue, or DB failover. |

---

## 4. INTERNAL SERVICE API CONTRACTS (PATTERN)
All services MUST declare their API contracts, including:
* Endpoint inventory.
* Request & Response JSON/Protobuf schemas.
* Required authorization scope.
* Failure modes & retry behaviors.

#### Example: Billing Service Invoice Contracts
* **`POST /v1/invoices`**
  * **Request:**
    ```json
    {
      "billing_account_id": "ba_001",
      "cycle_id": "cycle_001"
    }
    ```
  * **Response:**
    ```json
    {
      "invoice_id": "inv_001",
      "status": "generated"
    }
    ```
* **`GET /v1/invoices/{id}`**
  * Returns the complete invoice structure including line items, tax breakdown, and totals.

---

## 5. EXTERNAL INTEGRATION CONTRACTS
To prevent external domain model leakage, all partner integrations **MUST** conform to the **Adapter Model**. The adapter layer normalizes data between external partner APIs and the ZoikoNex internal model.

### 5.1 Tax Providers (SureTax / CereTax)
* **API Endpoint:** `POST /v1/tax/calculate`
* **Adapter Requirements:**
  * Real-time calculation under SLA.
  * Jurisdiction resolution (mapping coordinates/addresses to tax codes).
  * Fallback capability (use cached static tax tables if the external provider times out).
  * Normanlize calculations into the standard internal ZoikoNex tax schema.

### 5.2 Payment Gateways
* Must support standard tokenized authorization, capture, refund, and credit card processing operations.
* **Webhook reconciliation:** The adapter must ingest payment notifications asynchronously and map them to internal accounts.

### 5.3 Mobile Money
* Must support asynchronous payment confirmation.
* Must implement retry logic for callback delivery and reconciliation routines.

### 5.4 ILD Providers (NetworkIP-type)
* Must support automated daily rate deck ingestion and parsing.
* Implement dynamic routing selection based on price/quality.
* Standardize settlement reporting.

### 5.5 eSIM / RSP Providers
* Handle lifecycle callbacks and profile management:
  * Profile download
  * Profile swap
  * Profile suspend/resume

### 5.6 VAS / Device Protection (AKKO-type)
* Must support enrollment, cancellation, claim updates, and automated commission reporting.

---

## 6. EVENT CONTRACT SPECIFICATION

### 6.1 Event Naming Convention
Events must follow the strict hierarchy format:
`domain.entity.action.v1`

* **Examples:**
  * `billing.invoice.generated.v1`
  * `payment.capture.succeeded.v1`

### 6.2 Event Envelope (Mandatory)
Every event emitted on the ZoikoNex message broker must be encapsulated in this standard envelope:

```json
{
  "event_name": "billing.invoice.generated.v1",
  "event_id": "evt_001",
  "occurred_at": "2026-03-25T10:30:00Z",
  "tenant_id": "tn_001",
  "correlation_id": "cor_123",
  "payload": {}
}
```

### 6.3 Event Rules
* **Immutable:** Once published, an event payload cannot be modified.
* **Versioned:** Event schemas are managed and versioned in the Schema Registry.
* **Replay-Safe:** Consumers must be able to consume events sequentially from any offset.
* **Idempotent Consumers:** Downstream consumers must run a deduplication layer based on `event_id`.

### 6.4 Partitioning
* Partition Kafka topics by logical entity key (e.g. `subscriber_id`, `tenant_id`) to ensure strict in-order message processing per entity.

### 6.5 Retention Policies
| Retention Type | Duration | Examples |
| :--- | :--- | :--- |
| **Financial / Audit** | Long-term | Invoices, ledgers, payment logs. |
| **Operational** | Medium-term | Session logs, system telemetry. |
| **Debug** | Short-term | Trace dumps, error telemetry. |

### 6.6 Dead Letter Queue (DLQ)
* Mandatory for all critical topics. Messages failing to parse or process after maximum retry limits must be sent to the DLQ with error metadata.

---

## 7. WEBHOOK & CALLBACK SPECIFICATION
* **Protocol:** HTTPS only. No plain HTTP webhook URLs permitted.
* **Signed Payloads:** Payloads must be cryptographically signed using shared secret HMAC (e.g. `HMAC-SHA256`) in headers (e.g., `X-ZoikoNex-Signature`).
* **Idempotency:** Webhook handlers must expect `Idempotency-Key` or event IDs to prevent duplicate actions.
* **Retry Policy:** Webhooks must execute exponential backoff (e.g., starting at 5s, doubling up to max retry attempts) before falling back to a DLQ/alert system.

```json
{
  "event": "payment.succeeded",
  "id": "evt_123",
  "data": {}
}
```

---

## 8. SECURITY & AUTHORIZATION RULES

### 8.1 Token Model
* OAuth2 & JWT (RS256 signed).
* Short-lived access tokens (maximum TTL of 15 minutes).
* Refresh tokens must be rotated (RTR) and securely stored.

### 8.2 Service-to-Service Auth
* **mTLS (Mutual TLS):** Required for all synchronous internal communications.
* **Service Identity Enforced:** Strict verification of client identity certificates at ingress.

### 8.3 Tenant Isolation
* Mandatory enforcement at the API and database layer.
* Context information (tenant ID) must be extracted and validated on every request.
* No cross-tenant access allowed.

### 8.4 Partner Auth
* REST integration must use OAuth2 Client Credentials grant or API keys rotated regularly.
* Implement scoped permissions restricted to the partner's domain boundary.

---

## 9. CONTRACT TESTING REQUIREMENTS
* **OpenAPI / Swagger:** REST endpoints must validate against OpenAPI 3.0+ specifications.
* **AsyncAPI:** Event payloads must validate against AsyncAPI schema rules.
* **Schema Compatibility:** Backward-compatibility checks on the Schema Registry before deployment (no deleting fields, adding non-optional fields).
* **Mock Servers & Sandbox Integration Tests:** Compulsory testing of adapters against external sandbox mock servers in CI/CD pipeline.

---

## 10. CHANGE CONTROL & VERSIONING GOVERNANCE

### 10.1 Change Types & Actions
* **Breaking:** New major version. Requires a deprecation window and dual-publishing of endpoints/topics.
* **Non-breaking:** Extended backward-compatible fields in schemas.
* **Deprecation:** Explicit deprecation notification with a deprecation notice header and dual-version support.

### 10.2 Schema Evolution Rules
* Schema updates must be additive.
* Never remove required fields.
* Never rename existing fields.

---

## 11. DOMAIN OWNERSHIP MATRIX
Each of the 18 ZoikoNex domains has an appointed domain owner.
* No API, event contract, or integration adapter schema change may be merged or deployed without explicit sign-off from the domain owner.

---

## 12. ENFORCEMENT MODEL
Standards are enforced at multiple levels:
* **CI/CD Pipelines:** Automated linting of OpenAPI/AsyncAPI schemas, database migrations, and backward-compatibility gates.
* **Schema Registry:** Restricts the publication of incompatible event models.
* **API Gateway Validation:** Enforces mandatory headers, tenant-id injection, correlation tracking, and JWT signatures at edge routing.
* **Integration Certification:** Partner integrations must pass mock certification test suites.

---

## 13. FINAL DEFINITION
**ZoikoNex v2.3** is the authoritative interface control system governing all APIs, events, and integrations across the platform. It guarantees:
* Platform consistency
* Linear scalability
* Integration reliability
* Regulatory and BSS compliance
* High engineering velocity without architectural chaos
