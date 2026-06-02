# ZoikoNex Identity & Tenancy Domain Model Specification

This specification formalizes the behavioral, lifecycle, and interaction rules for the **Identity & Tenancy** domain aggregates. This document serves as the absolute functional blueprint for developers during detailed aggregate and database adapter implementations.

---

## 1. Aggregate Behavioral Specifications

### A. Tenant Aggregate [Tenancy Context]
* **Structural Invariants:**
  * Must hold at least one active **Brand** (creation fails if zero brands are mapped).
  * `DomainSuffix` must be unique across all active Tenants in the global registry.
  * `TenantID` is strictly immutable.
* **Business Rules:**
  * Transition to `Suspended` immediately cascades state suspension to all associated Brands, active Users, and Service Accounts.
  * Custom configurations (SSO, SMTP) are only editable when the state is `Active`.
* **State Transitions:**
  | Source State | Trigger (Command) | Target State | Domain Event Fired |
  | :--- | :--- | :--- | :--- |
  | `None` | `ProvisionTenant` | `Provisioned` | `TenantProvisioned` |
  | `Provisioned` | `ActivateTenant` | `Active` | `TenantActivated` |
  | `Active` | `SuspendTenant` | `Suspended` | `TenantSuspended` |
  | `Suspended` | `ReactivateTenant` | `Active` | `TenantReactivated` |
  | `Suspended` | `ArchiveTenant` | `Archived` | `TenantArchived` |
* **Relationships:**
  * One-to-Many logical boundary containment of `Brand` entities.
  * Direct isolation boundary for all downstream context models (Users, Service Accounts, Policies reference `TenantID`).
* **Validation Rules:**
  * `TenantID`: Must be a cryptographically secure UUIDv4.
  * `DomainSuffix`: Regex validation matching standard RFC 1035 hostnames.

---

### B. User Aggregate [Human Identity Context]
* **Structural Invariants:**
  * Must bind to exactly one valid `TenantID` and at most one `BrandID`.
  * `Email` must be unique within the specific `TenantID` domain scope.
  * `CredentialID` is mandatory when User transitions past `Registered` state.
* **Business Rules:**
  * Transition to `Suspended` instantly triggers session invalidation events.
  * Direct structural references to password strings are strictly forbidden in this aggregate.
* **State Transitions:**
  | Source State | Trigger (Command) | Target State | Domain Event Fired |
  | :--- | :--- | :--- | :--- |
  | `None` | `RegisterUser` | `Registered` | `UserRegistered` |
  | `Registered` | `VerifyMFA` | `Active` | `UserActivated` |
  | `Active` | `SuspendUser` | `Suspended` | `UserSuspended` |
  | `Suspended` | `UnlockUser` | `Active` | `UserUnlocked` |
  | `Active` | `TerminateUser` | `Terminated` | `UserTerminated` |
* **Relationships:**
  * Associated with exactly one `Credential` aggregate (reference by `CredentialID` only).
  * Parent boundary for ephemeral user `Session` aggregates.
* **Validation Rules:**
  * `Email`: Validated against standard email address formats (RFC 5322).
  * `FullName`: String boundary check [minimum 2, maximum 100 characters].

---

### C. ServiceAccount Aggregate [Machine Identity Context]
* **Structural Invariants:**
  * `TechnicalName` must be unique within the `TenantID` boundary.
  * Cannot link to any physical person or interactive credentials.
* **Business Rules:**
  * Transition to `Suspended` immediately invalidates all active gRPC interceptor keys.
* **State Transitions:**
  | Source State | Trigger (Command) | Target State | Domain Event Fired |
  | :--- | :--- | :--- | :--- |
  | `None` | `CreateServiceAccount` | `Active` | `ServiceAccountCreated` |
  | `Active` | `SuspendServiceAccount` | `Suspended` | `ServiceAccountSuspended` |
  | `Suspended` | `ReactivateServiceAccount` | `Active` | `ServiceAccountReactivated` |
  | `Active` | `TerminateServiceAccount` | `Terminated` | `ServiceAccountTerminated` |
* **Relationships:**
  * Parent root for `APIKey` and `ClientCredential` aggregates.
* **Validation Rules:**
  * `TechnicalName`: Alphanumeric and hyphens only (`^[a-z0-9-_]+$`).

---

### D. Credential Aggregate [Credential Context]
* **Structural Invariants:**
  * Associated with exactly one `IdentityID` (reference to User).
  * Cryptographic password hashes must utilize strong hashing algorithms (e.g. Argon2id).
* **Business Rules:**
  * A new password cannot match any value present in the last 5 `PasswordHistory` entries.
  * Transitions to `Locked` automatically after 5 consecutive failed login attempts.
* **State Transitions:**
  | Source State | Trigger (Command) | Target State | Domain Event Fired |
  | :--- | :--- | :--- | :--- |
  | `None` | `BindCredential` | `Active` | `CredentialInitialized` |
  | `Active` | `RecordAuthFailure` | `Locked` (if count >= 5) | `CredentialLocked` |
  | `Locked` | `AdminUnlock` | `Active` | `CredentialUnlocked` |
* **Relationships:**
  * Decoupled from `User` aggregate root. Evaluated only inside the Credential Context.
* **Validation Rules:**
  * Password Hash: Must comply with Argon2id format strings.
  * `MFASecret`: Cryptographically random Base32 encoded string.

---

### E. APIKey Aggregate [Machine Identity Context]
* **Structural Invariants:**
  * Must reference a valid `ServiceAccountID`.
  * The APIKey value itself must never be stored in plain text. Only the cryptographically salted hash is persisted (`TokenHash`).
* **Business Rules:**
  * Key lifespan cannot exceed a maximum duration of 365 days.
  * Cannot be unrevoked or reactivated once transitioning to `Revoked`.
* **State Transitions:**
  | Source State | Trigger (Command) | Target State | Domain Event Fired |
  | :--- | :--- | :--- | :--- |
  | `None` | `IssueAPIKey` | `Active` | `APIKeyIssued` |
  | `Active` | `RevokeAPIKey` | `Revoked` | `APIKeyRevoked` |
  | `Active` | `SysExpiryTimeReached` | `Expired` | `APIKeyExpired` |
* **Validation Rules:**
  * `TokenPrefix`: Exactly 8 random characters.
  * `TokenHash`: Standard SHA-256 string representation.

---

### F. ClientCredential Aggregate [Machine Identity Context]
* **Structural Invariants:**
  * `ClientID` must be globally unique.
  * Associated with exactly one `ServiceAccountID`.
* **Business Rules:**
  * `AllowedScopes` must be a subset of overall scopes permitted by the Tenant subscription plan.
* **State Transitions:**
  | Source State | Trigger (Command) | Target State | Domain Event Fired |
  | :--- | :--- | :--- | :--- |
  | `None` | `RegisterOAuthClient` | `Active` | `OAuthClientRegistered` |
  | `Active` | `RotateSecret` | `Active` | `OAuthClientSecretRotated` |
  | `Active` | `RevokeOAuthClient` | `Revoked` | `OAuthClientRevoked` |

---

### G. Role Aggregate [Authorization Context]
* **Structural Invariants:**
  * `Name` must be unique within the `TenantID` scope.
* **Business Rules:**
  * Deleting a `Role` triggers an event that immediately purges local evaluation caches across downstream services.
* **State Transitions:**
  * `Active` -> `Inactive`.

---

### H. Permission Aggregate [Authorization Context]
* **Structural Invariants:**
  * `Action` must match standard namespace formats (`domain:subdomain:action`).
  * `ResourcePattern` must comply with URN syntax matching rule engines.

---

### I. AccessPolicy Aggregate [Authorization Context]
* **Structural Invariants:**
  * `PolicySignature` must be a valid cryptographic HMAC of the rules array, verified dynamically using a key managed in HashiCorp Vault.
* **Business Rules:**
  * Policies mapping wildcard resources (`*`) under an `Allow` effect can only be assigned to a `Platform Owner` or verified `Tenant Admin` context.
* **State Transitions:**
  | Source State | Trigger (Command) | Target State | Domain Event Fired |
  | :--- | :--- | :--- | :--- |
  | `None` | `DraftPolicy` | `Draft` | `PolicyDrafted` |
  | `Draft` | `SignAndPublish` | `Active` | `PolicyPublished` |
  | `Active` | `RevokePolicy` | `Deprecated` | `PolicyDeprecated` |

---

### J. Group Aggregate [Authorization Context]
* **Structural Invariants:**
  * `MemberIDs` set cannot contain service accounts. Only human User IDs are valid members.

---

### K. Session Aggregate [Session Context]
* **Structural Invariants:**
  * `UserID` must reference an active Human User aggregate.
  * Session lifetime is strictly capped at a maximum of 24 hours.
* **State Transitions:**
  | Source State | Trigger (Command) | Target State | Domain Event Fired |
  | :--- | :--- | :--- | :--- |
  | `None` | `CreateSession` | `Active` | `SessionStarted` |
  | `Active` | `Logout` | `Revoked` | `SessionEnded` |
  | `Active` | `InactivityTimeout` | `Expired` | `SessionExpired` |

---

### L. AuditTrail Aggregate [Audit Context]
* **Structural Invariants:**
  * **Strictly Immutable:** Absolutely no transitions allow updating or deleting records once persisted.
  * Must hold a cryptographic checksum linking the entry to the preceding entry in the table, forming a sequential audit chain.

---

## 2. Aggregate Interaction Model

These sequence models detail the structural collaborations required across contexts:

### Scenario A: Tenant Provisioning Workflow

```mermaid
sequenceDiagram
    autonumber
    actor Admin as Platform Owner
    participant TS as Tenancy Service [Tenant Aggregate]
    participant AS as Authorization Service [Role/Policy Aggregates]
    participant K as Kafka Broker
    participant Aud as Audit Service [AuditTrail Aggregate]
    
    Admin->>TS: ProvisionTenant(Name, Domain, InitialAdminEmail)
    activate TS
    TS->>TS: Validate Unique Domain & Instatiate Tenant Root
    TS->>TS: Create Brand logical entities
    TS-->>K: Publish TenantProvisioned Event
    deactivate TS
    
    activate K
    K-->>AS: Consume TenantProvisioned
    activate AS
    AS->>AS: Generate default Tenant Admin Role
    AS->>AS: Generate Default Access Policies
    AS->>AS: Apply Vault signature keys
    AS-->>K: Publish DefaultPoliciesProvisioned
    deactivate AS
    
    K-->>Aud: Consume TenantProvisioned
    activate Aud
    Aud->>Aud: Validate & Write Immutable Entry (ZN-AUD-001)
    deactivate Aud
    deactivate K
```

### Scenario B: Human User Authentication & Session Issuance

```mermaid
sequenceDiagram
    autonumber
    actor User as User Agent
    participant IS as Identity Service [User Aggregate]
    participant CS as Credential Service [Credential Aggregate]
    participant SS as Session Service [Session Aggregate]
    participant K as Kafka Broker
    
    User->>IS: LoginChallenge(Email, Password)
    activate IS
    IS->>IS: Verify Active Status
    IS->>CS: VerifyPassword(UserAggregate.CredentialID, Password)
    activate CS
    CS->>CS: Execute Argon2id Hash Match
    alt Failed Password Match
        CS->>CS: Increment Failure Count
        alt Failures >= 5
            CS->>CS: transition state to Locked
            CS-->>K: Publish CredentialLocked Event
        end
        CS-->>IS: PasswordMismatchError
        IS-->>User: AuthenticationFailed
    else Successful Match
        CS->>CS: Reset Failure Count
        CS-->>IS: Success
        deactivate CS
        IS->>SS: GenerateSession(UserID, DeviceFingerprint)
        activate SS
        SS->>SS: Mint Ephemeral Session Root
        SS->>SS: Create Session JWT with dynamic session ID claim
        SS-->>IS: TokenResponse
        deactivate SS
        IS-->>User: TokenResponse
    end
    deactivate IS
```

---

## 3. Domain Event Catalog

All domain events are published to Kafka via the **Transactional Outbox** pattern, guaranteeing at-least-once delivery.

| Event Name | Topic | Publisher (Aggregate) | Payload Attributes | Key Consumer Action |
| :--- | :--- | :--- | :--- | :--- |
| `TenantProvisioned` | `tenancy.tenant.provisioned` | `Tenant` | `TenantID, DomainSuffix, DefaultBrandID, Timestamp` | Downstream Auth Context initializes default admin access policies. |
| `TenantSuspended` | `tenancy.tenant.suspended` | `Tenant` | `TenantID, SuspendedAt, Reason` | Downstream services block gRPC ingress context filters for matching ID. |
| `UserRegistered` | `identity.user.registered` | `User` | `UserID, TenantID, BrandID, Email, CredentialID` | Trigger verification email workflow activity in Temporal. |
| `CredentialLocked` | `credential.locked` | `Credential` | `CredentialID, IdentityID, BlockedAt, Reason` | Asynchronously log critical security audit block; notify user. |
| `SessionStarted` | `session.started` | `Session` | `SessionID, UserID, DeviceFingerprint, ExpiresAt` | Register active session ID tracking maps. |
| `SessionRevoked` | `session.revoked` | `Session` | `SessionID, UserID, RevokedAt, Initiator` | Evict active L1 memory cache; publish to Redis Bloom Filter. |
| `PolicyPublished` | `authorization.policy.published` | `AccessPolicy` | `PolicyID, TenantID, SubjectID, SubjectType, Signature` | Invalidate all local Go L1 caches and L2 Redis cached policy trees. |

---

## 4. State Machine Catalog

The exact state machine transitions for core aggregates are specified below:

### A. Tenant Aggregate State Machine

```mermaid
stateDiagram-v2
    [*] --> Provisioned : Command: ProvisionTenant
    Provisioned --> Active : Command: ActivateTenant (Initial setup complete)
    Active --> Suspended : Command: SuspendTenant (Billing issue / abuse)
    Suspended --> Active : Command: ReactivateTenant
    Suspended --> Archived : Command: ArchiveTenant (Permanent close)
    Archived --> [*]
```

### B. Human User Aggregate State Machine

```mermaid
stateDiagram-v2
    [*] --> Registered : Command: RegisterUser
    Registered --> Active : Command: VerifyMFA
    Active --> Suspended : Command: SuspendUser (Admin action / security lockout)
    Suspended --> Active : Command: UnlockUser
    Active --> Terminated : Command: TerminateUser (GDPR / Offboarding)
    Suspended --> Terminated : Command: TerminateUser
    Terminated --> [*]
```

### C. Cryptographic Credential State Machine

```mermaid
stateDiagram-v2
    [*] --> Active : Command: BindCredential
    Active --> Locked : Command: RecordAuthFailure (Failures >= 5)
    Locked --> Active : Command: AdminUnlock (Security verification successful)
```

### D. Service Account APIKey State Machine

```mermaid
stateDiagram-v2
    [*] --> Active : Command: IssueAPIKey
    Active --> Expired : Command: SysExpiryTimeReached (Age > 365 Days)
    Active --> Revoked : Command: RevokeAPIKey (Manual / SA suspended)
    Expired --> [*]
    Revoked --> [*]
```

---

## 5. Open Architecture Decisions

### ZN-ADR-002: Transactional Outbox Polling Strategy
* **Context:** The system utilizes a Transactional Outbox to publish Kafka events within local Postgres transactions. We must determine the polling mechanism to stream outbox records to Kafka.
* **Options:**
  1. **Query-Based Polling:** Background worker queries outbox table (`SELECT * FROM outbox WHERE status = 'PENDING' FOR UPDATE`) every 100ms.
  2. **Change Data Capture (Debezium):** Reads PostgreSQL Write-Ahead Log (WAL) directly to capture outbox table insertions.
* **Outcome:** **Option 2 (CDC / Debezium).** It bypasses application database query load, prevents table locking contentions, and scales to high-throughput transactions cleanly.

### ZN-ADR-003: Dynamic PolicyHMAC Verification Keys
* **Context:** Database-driven policies require cryptographic signing to prevent tampering via direct database modifications.
* **Options:**
  1. **Vault Transit Engine:** Microservice calls Vault's `/transit/sign` API during policy writes and `/verify` during evaluation check.
  2. **Local Memory Symmetric Keys:** On start, microservice fetches a static symmetric master key from Vault and executes standard HMAC check locally in memory.
* **Outcome:** **Option 2 (Local Memory Symmetric Keys).** Calling Vault `/verify` API during every access evaluation creates an unacceptable performance bottleneck. Fetching the key on start and performing the HMAC verification in-memory keeps evaluation checks at sub-millisecond execution speeds. Key rotation is triggered via Kafka notification.
