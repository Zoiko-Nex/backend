# ZoikoNex Identity & Tenancy Proto Design Specification

This specification formalizes the Protobuf package structures, dynamic namespaces, versioning systems, and service definitions used by backend teams to compile standard gRPC code stubs.

---

## 1. Protobuf Package Layout & Namespace Design

To prevent logical boundary leakage and optimize compilation imports, `.proto` files are segregated into explicit namespace paths matching the bounded contexts.

### Proto Folder Directory Layout:
```
proto/zoikonex/
├── tenancy/
│   └── v1/
│       ├── tenancy_service.proto     # TenancyService & TenantConfigurationService
│       └── tenancy_messages.proto    # Tenant & Brand messages
├── identity/
│   └── v1/
│       ├── user_service.proto        # UserService & user structures
│       └── machine_service.proto     # MachineIdentityService & SA structures
├── credential/
│   └── v1/
│       ├── credential_service.proto  # CredentialService
│       └── credential_messages.proto # Password, WebAuthn, MFA message definitions
├── authorization/
│   └── v1/
│       ├── auth_admin_service.proto  # AuthorizationAdminService
│       ├── evaluator_service.proto   # AccessEvaluatorService
│       └── auth_messages.proto       # Role, Policy, Group message models
└── audit/
    └── v1/
        ├── audit_service.proto       # AuditTrailService (Query Only)
        └── audit_messages.proto      # Audit log definitions
```

---

## 2. Proto Schema Versioning Strategy

All Protobuf definitions enforce the standard OIDC and gRPC versioning constraints:
* **Production Version Namespace:** All active proto definitions are defined under the `.v1` namespace (e.g. `package zoikonex.identity.user.v1;`).
* **Semantic Compatibility Guard:** Changes to messages must maintain strict backward compatibility. Field deletions or index tag modifications are blocked by standard Buf linting rules in CI pipelines.
* **Next Major Overhaul (`.v2`):** Breaking changes are isolated by creating new `.v2` folders and package definitions, running in parallel with `.v1` endpoints until deprecation loops complete.

---

## 3. Conceptual Service & Message Definitions (Protobuf Ready)

The following structure outlines the protobuf-ready message schema models for compilation:

### A. AccessEvaluatorService Messages
Conceptual contract mapping the high-performance access checks:

#### Message: `CheckAccessRequest`
* Field `1`: `subject_id` (`string` - UUIDv4 user/SA identifier)
* Field `2`: `subject_type` (`string` - ENUM: User, ServiceAccount, Group)
* Field `3`: `action` (`string` - e.g. "telecom:cdr:read")
* Field `4`: `resource_urn` (`string` - e.g. "urn:zoikonex:billing:acme:123")
* Field `5`: `environment` (`map<string, string>` - dynamic environmental context tags like `mfa_verified`)

#### Message: `CheckAccessResponse`
* Field `1`: `allowed` (`bool` - Final decision verdict)
* Field `2`: `evaluation_id` (`string` - UUID matching audit log traces)

---

### B. SessionService Messages
Conceptual contract mapping interactive user logins:

#### Message: `CreateSessionRequest`
* Field `1`: `email` (`string`)
* Field `2`: `password` (`string`)
* Field `3`: `device_fingerprint` (`string`)
* Field `4`: `mfa_otp_token` (`string` - optional)

#### Message: `CreateSessionResponse`
* Field `1`: `access_token` (`string` - Stateless JWT payload)
* Field `2`: `refresh_token` (`string` - Stateful rotated token)
* Field `3`: `session_id` (`string`)
* Field `4`: `expires_at` (`google.protobuf.Timestamp`)

---

## 4. Protobuf Rich Error Payload Schema

To pass structured validation or step-up errors across microservices without losing type definitions, the error contracts utilize Protobuf's standard `google.rpc.Status` dynamic details:

```
google.rpc.Status
├── code (int32 - official gRPC error code)
├── message (string - user-friendly explanation)
└── details (repeated google.protobuf.Any - rich custom payloads)
```

### Custom Error Details Messages:

#### 1. `MFAChallengeRequired`
* Field `1`: `step_up_token` (`string` - Temporary cryptographically signed token enclosing authentication state, TTL 5m)
* Field `2`: `mfa_type` (`string` - ENUM: TOTP, WebAuthn)
* Field `3`: `message` (`string` - Instructions)

#### 2. `ValidationFailureDetail`
* Field `1`: `field` (`string` - Name of missing/failed parameter, e.g. `metadata.x-tenant-id`)
* Field `2`: `reason` (`string` - Validation reason, e.g. `uuid_invalid`)

#### 3. `ResourceLockedDetail`
* Field `1`: `resource_urn` (`string` - URN of locked resource)
* Field `2`: `locked_until` (`google.protobuf.Timestamp`)
