# ZoikoNex Identity & Tenancy gRPC Contract Specification

This specification formalizes the physical gRPC service boundaries, interface catalogs, validation constraints, metadata-based context propagation, and error structures for the **Identity & Tenancy microservices**.

---

## 1. Service Boundaries & Responsibilities

The service boundary is decomposed into eight isolated, highly decoupled gRPC service namespaces to optimize security clearance, database pooling, and independent horizontal scaling under load.

```mermaid
graph TD
    subgraph "Public API Gateway / External Consumers Ingress"
        GW[gRPC Ingress Interceptor]
    end
    
    subgraph "Microservice Service Boundaries"
        GW --> TS[TenancyService]
        GW --> TCS[TenantConfigurationService]
        GW --> US[UserService]
        GW --> SS[SessionService]
        GW --> CS[CredentialService]
        GW --> AAS[AuthorizationAdminService]
        GW --> AES[AccessEvaluatorService]
        GW --> AUD[AuditTrailService]
    end
```

### Namespace Assignments:
1. **`zoikonex.identity.tenancy.v1.TenancyService`:** Handles high-value tenant provisioning, activation, and brand creation lifecycles.
2. **`zoikonex.identity.tenancy.v1.TenantConfigurationService`:** Manages dynamic tenant styling details, custom domains, SMTP, and SSO integrations.
3. **`zoikonex.identity.user.v1.UserService`:** Manages human user profile structures, onboarding registration, contact updates, and terminations.
4. **`zoikonex.identity.session.v1.SessionService`:** Manages interactive OIDC logins, token issuance/refresh, logouts, session audits, and customer support user impersonations. High write scale (Redis-backed).
5. **`zoikonex.identity.credential.v1.CredentialService`:** High-security boundary managing interactive authenticator modifications, password rotations, and WebAuthn credentials.
6. **`zoikonex.identity.authorization.v1.AuthorizationAdminService`:** Handles CRUD metadata operations for administrative mapping of Roles, Permissions, dynamic AccessPolicies, and Groups.
7. **`zoikonex.identity.authorization.v1.AccessEvaluatorService`:** Query-only, high-performance evaluation engine executing permission access checks. Decoupled from admin write paths.
8. **`zoikonex.identity.audit.v1.AuditTrailService`:** Query-only compliance log pipeline. Exposes no write RPCs.

---

## 2. Inbound Metadata & Context Propagation Interceptors

All gRPC interfaces execute a global interceptor stack to extract and inject propagation headers prior to use case delivery:

### Context Propagation Headers:
* **`x-tenant-id` (UUIDv4):** Binds the request strictly to a tenant isolation boundary.
* **`x-brand-id` (UUIDv4):** Binds the request to a specific brand segment.
* **`x-correlation-id` (UUIDv4):** Distributed operation tracer tracking transactions.
* **`traceparent` (W3C standard header):** Propagates tracing boundaries (`version-traceID-parentID-traceFlags`) conforming to W3C Trace Context specifications.
* **OpenTelemetry Baggage:** The gRPC interceptor extracts `tenant_id` and `brand_id` values from gRPC metadata and injects them into the distributed OpenTelemetry Baggage layer, enabling downstream automated database query tagging.

---

## 3. Standardized Error Model & gRPC Mapping

Internal business domain, persistence, or validation errors are mapped to official gRPC status codes at the service interceptor boundary:

| Internal Error Condition | gRPC Status Code | Client Payload Metadata |
| :--- | :--- | :--- |
| Dynamic policy rule verification failed. | `PERMISSION_DENIED` | Reason string (e.g. `policy_reject`). |
| Inbound request headers missing `x-tenant-id`. | `INVALID_ARGUMENT` | Field details listing `metadata.x-tenant-id`. |
| Auth JWT has expired or token signature is invalid. | `UNAUTHENTICATED` | Token status string (`expired_token`). |
| Database query returns zero matching rows. | `NOT_FOUND` | Resource URN and entity identifier. |
| Duplicate Technical Name or domain suffix. | `ALREADY_EXISTS` | Conflicting element name. |
| Command executed on a suspended Tenant account. | `FAILED_PRECONDITION`| Account state (`Suspended`). |
| Database transaction timeout or lock conflict. | `INTERNAL` | Hidden raw trace, generic user-facing message. |
| Call requires dynamic step-up authentication. | `UNAUTHENTICATED` | Custom header metadata: `step-up-challenge=MFA`. |

---

## 4. API Idempotency & Cursor-Based Pagination Standards

### Idempotency Key Handshake
For non-idempotent mutation RPC calls (e.g., `ProvisionTenant`, `OnboardUser`), the client must supply a unique value in the `idempotency-key` metadata header.
* The gRPC interceptor executes a Redis check: `SET idempotency:{key} PENDING EX 120 NX`.
* If the key exists, it blocks duplicate execution and returns the cached response or throws `ABORTED` if the command is in progress.
* Once committed, the response payload is cached in Redis with a 24-hour TTL.

### Pagination Standards (Cursor Mapping)
All list RPC methods (e.g. listing audit logs or users) must implement standard cursor-based pagination parameters to prevent memory exhaustion:
* **Request Shape:**
  * `page_size` (`int32`): Maximum rows requested (default 20, strict cap of 100).
  * `cursor_token` (`string`): Cryptographic base64 token wrapping the last processed primary sort ID and timestamp (`id:timestamp`).
* **Response Shape:**
  * `next_page_token` (`string`): Cursor token to fetch the next batch. If empty, the client has reached the end.

---

## 5. Comprehensive RPC Catalog & Contracts

### A. TenancyService
Manages high-value tenant lifecycles.

* **`rpc ProvisionTenant(ProvisionTenantRequest) returns (ProvisionTenantResponse);`**
  * *Request:* `Name (string), DomainSuffix (string), BrandName (string), CodeName (string)`
  * *Response:* `TenantID (string), BrandID (string)`
  * *Validation:* `DomainSuffix` matching `^[a-z0-9.-]+\.[a-z]{2,}$`.
  * *Auth:* Restricted to `Platform Owner` (`Effect: Allow, Action: tenancy:tenant:create`).
  * *Idempotency:* Enforced via `idempotency-key`.
* **`rpc SuspendTenant(SuspendTenantRequest) returns (SuspendTenantResponse);`**
  * *Request:* `TenantID (string), Reason (string)`
  * *Response:* `SuspendedAt (timestamp)`
  * *Auth:* `Platform Owner`.

* **`rpc CreateBrand(CreateBrandRequest) returns (CreateBrandResponse);`**
  * *Request:* `TenantID (string), Name (string), CodeName (string)`
  * *Response:* `BrandID (string)`
  * *Validation:* `CodeName` matching `^[a-z0-9-]+$`.
  * *Auth:* `Tenant Admin` (`Action: tenancy:brand:create`).

---

### B. TenantConfigurationService
Manages dynamic tenant customization parameters.

* **`rpc ConfigureTenantSSO(ConfigureSSORequest) returns (ConfigureSSOResponse);`**
  * *Request:* `TenantID (string), ClientID (string), IssuerURL (string), Scopes (repeated string)`
  * *Auth:* `Tenant Admin`.
* **`rpc ConfigureTenantBranding(ConfigureBrandingRequest) returns (ConfigureBrandingResponse);`**
  * *Request:* `TenantID (string), BrandID (string), ThemePrimaryColor (string), LogoURL (string), SmtpHost (string)`
  * *Auth:* `Brand Admin`.

---

### C. UserService
Manages human users profile metadata.

* **`rpc RegisterUser(RegisterUserRequest) returns (RegisterUserResponse);`**
  * *Request:* `TenantID (string), BrandID (string), Email (string), FullName (string)`
  * *Response:* `UserID (string), Status (string)`
  * *Validation:* `Email` conforms to standard RFC 5322 specs.
  * *Auth:* `Tenant Admin` or public sign-up gateway endpoint.
  * *Idempotency:* Enforced via `idempotency-key`.
* **`rpc TerminateUser(TerminateUserRequest) returns (TerminateUserResponse);`**
  * *Request:* `UserID (string)`
  * *Response:* `AnonymizedAt (timestamp)`
  * *Auth:* `Tenant Admin` (`Action: identity:user:delete`). Cascades to hard-delete credential mappings.

---

### D. SessionService
Manages ephemeral interactive sessions. High-throughput boundary.

* **`rpc CreateSession(CreateSessionRequest) returns (CreateSessionResponse);`**
  * *Request:* `Email (string), Password (string), DeviceFingerprint (string), MFAOTPToken (string)`
  * *Response:* `AccessToken (string), RefreshToken (string), SessionID (string), ExpiresAt (timestamp)`
  * *Validation:* Evaluates matching Argon2id hashes in Credential context.
* **`rpc RefreshToken(RefreshTokenRequest) returns (RefreshTokenResponse);`**
  * *Request:* `RefreshToken (string), SessionID (string)`
  * *Response:* `AccessToken (string), RefreshToken (string), ExpiresAt (timestamp)`
  * *Validation:* Checks distributed Redis session revocation Bloom Filter.
* **`rpc TerminateSession(TerminateSessionRequest) returns (TerminateSessionResponse);`**
  * *Request:* `SessionID (string)`
  * *Response:* `Success (bool)`
  * *Consumer Expectation:* Evicts active Redis cache; publishes session ID to Kafka.
* **`rpc ImpersonateUser(ImpersonationRequest) returns (ImpersonationResponse);`**
  * *Request:* `TargetUserID (string), ImpersonatorID (string), Reason (string), ExpirationDuration (int32)`
  * *Response:* `DelegatedAccessToken (string)`
  * *Auth:* Restricted to audited `Support Admin` holding temporary authorization tokens.

---

### E. CredentialService
High-security cryptographic authenticator modifier.

* **`rpc SetPassword(SetPasswordRequest) returns (SetPasswordResponse);`**
  * *Request:* `UserID (string), OldPassword (string), NewPassword (string)`
  * *Auth:* Enforces **Step-Up Authentication Interceptor**. Caller must supply a valid `step-up-token` in gRPC metadata confirming MFA check within the past 5 minutes.
* **`rpc RegisterWebAuthnKey(WebAuthnRegisterRequest) returns (WebAuthnRegisterResponse);`**
  * *Request:* `UserID (string), CredentialID (string), PublicKey (string)`
  * *Auth:* Step-Up Authentication Required.

---

### F. AuthorizationAdminService
Administrative metadata configuration service.

* **`rpc CreateRole(CreateRoleRequest) returns (CreateRoleResponse);`**
  * *Request:* `TenantID (string), Name (string), Description (string)`
  * *Response:* `RoleID (string)`
  * *Auth:* `Tenant Admin` (`Action: authorization:role:create`).
* **`rpc MapAccessPolicy(MapPolicyRequest) returns (MapPolicyResponse);`**
  * *Request:* `TenantID (string), SubjectID (string), SubjectType (string), Rules (repeated PolicyRule)`
  * *Response:* `PolicyID (string), Signature (string)`
  * *Auth:* Restrictive `Tenant Admin` validation. The dynamic rules must be cryptographically signed by the backend using Vault keys before storage.
* **`rpc AssignUserToGroup(GroupAssignmentRequest) returns (GroupAssignmentResponse);`**
  * *Request:* `GroupID (string), UserID (string)`
  * *Response:* `Success (bool)`
  * *Auth:* `Tenant Admin`.

---

### G. AccessEvaluatorService
Query-only, microsecond-latency authorization check engine.

* **`rpc CheckAccess(CheckAccessRequest) returns (CheckAccessResponse);`**
  * *Request:* `SubjectID (string), SubjectType (string), Action (string), ResourceURN (string), Environment (map<string, string>)`
  * *Response:* `Allowed (bool), EvaluationID (string)`
  * *SLA:* Max latency < 2ms under concurrent peak loads.
* **`rpc BatchCheckAccess(BatchCheckAccessRequest) returns (BatchCheckAccessResponse);`**
  * *Request:* `SubjectID (string), SubjectType (string), Requests (repeated CheckAccessRequest)`
  * *Response:* `Results (repeated CheckAccessResponse)`
  * *SLA:* Max latency < 5ms for up to 20 batched evaluations.

---

### H. AuditTrailService
Strictly query-only compliance pipeline.

* **`rpc ListAuditTrails(AuditQueryRequest) returns (AuditQueryResponse);`**
  * *Request:* `TenantID (string), ActorID (string), EventType (string), StartTime (timestamp), EndTime (timestamp), PageSize (int32), CursorToken (string)`
  * *Response:* `Events (repeated AuditLogEvent), NextPageToken (string)`
  * *Paging:* Enforces strict **Cursor-Based Pagination**.
  * *Auth:* `Tenant Admin` or regulatory auditors (`Action: audit:logs:read`).
