# ZoikoNex Identity & Tenancy OAuth2 / OIDC Contract Specification

This specification formalizes the federated identity and security token token exchange protocols for the ZoikoNex platform, satisfying all OAuth2 and OpenID Connect (OIDC) standard requirements.

---

## 1. OAuth2 / OIDC Flow Specifications

### A. Authorization Code Flow with PKCE (Interactive Human Users)
Used by Single Page Applications (SPAs), mobile clients, and interactive web portals.
1. **Initiation:** The client generates a random `code_verifier` and hashes it (SHA-256) to produce the `code_challenge`.
2. **Redirect to Ingress Login:** The client redirects the user agent to `/oauth/v1/authorize` with metadata parameters:
   * `response_type=code`, `client_id`, `redirect_uri`, `scope=openid profile email`, `state`, `code_challenge`, and `code_challenge_method=S256`.
3. **MFA Challenge & Authentication:** The Ingress gateway captures `x-tenant-id` and `x-brand-id` and prompts user authentication.
4. **Auth Code Issue:** Upon success, the server redirects back to `redirect_uri` with a temporary, single-use `code` (TTL 60s).
5. **Token Exchange:** The client sends a `POST /oauth/v1/token` request holding `grant_type=authorization_code`, `code`, `client_id`, `redirect_uri`, and the plaintext `code_verifier`.
6. **Token Verification & Response:** The server hashes `code_verifier`, matches it to the registered `code_challenge`, and issues tokens.

---

### B. Refresh Token Flow (Token Renewals)
Enables clients to rotate short-lived access tokens without forcing interactive user logins.
1. **Initiation:** Client executes a `POST /oauth/v1/token` query.
2. **Request Parameters:** `grant_type=refresh_token`, `refresh_token`, `client_id`.
3. **Verification Constraints:**
   * Checks the distributed Redis session blocklist.
   * Compares the hashed token prefix against `identity.sessions`.
   * **Token Rotation (RTR):** The server invalidates the used refresh token, issues a *new* refresh token, and a new access token, preventing replay attacks.

---

### C. Client Credentials Flow (Machine-to-Machine Service Auth)
Enables secure service-to-service internal or external communication using client identifiers.
1. **Initiation:** Client calls `POST /oauth/v1/token`.
2. **Request Parameters:** `grant_type=client_credentials`, `client_id`, `client_secret`, `scope`.
3. **Verification Constraints:** Checks client status in `identity.client_credentials`, validates the encrypted secret hash via HashiCorp Vault transit decryption, verifies that requested scopes reside within permitted Tenant limits, and issues an access token (no refresh token is issued for client credentials).

---

### D. Service Account Flow (Custom API Key Authentication)
Custom flow designed for external developer API key authentications.
1. **Initiation:** Partner server includes the API key in the gRPC/HTTP metadata header: `Authorization: Bearer zoiko_live_keyPrefix.keySecret`.
2. **Verification Constraints:**
   * Gateway extracts the 8-character `token_prefix`.
   * Queries `identity.api_keys` to fetch the registered key hash.
   * Hashes the incoming secret and matches it.
   * Instantly grants access under the associated `ServiceAccount` scopes, bypassing interactive session constraints.

---

## 2. Session & Token Lifecycles

```
User Interactive Login
      │
      ├──> Ephemeral Session Root Created (Redis TTL: 24 Hours max)
      │
      ├──> JWT Access Token Issued (Stateless TTL: 15 Minutes)
      │
      └──> Stateful Refresh Token Issued (Stateful TTL: 30 Days, Rotated)
```

* **Session Invalidation:** Revoking a session immediately purges the session ID from Redis, invalidating all associated refresh tokens, and registers the session signature in the 15-minute Redis Bloom Filter.

---

## 3. JWT Claims Design

All issued Access Tokens conform to standard JWT RFC 7519 specifications. To prevent database lookup queries in downstream microservices, the JWT houses all required isolation, identity, and authorization attributes.

### Access Token JWT Payload Structure:
```json
{
  "iss": "https://identity.zoikonex.com",
  "sub": "usr_9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d",
  "aud": "https://api.zoikonex.com",
  "exp": 1780416900,
  "nbf": 1780416000,
  "iat": 1780416000,
  "jti": "jti_4f849a9b-dc7c-47bc-98de-126db7819cde",
  "tenant_id": "ten_1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d",
  "brand_id": "brnd_9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c",
  "identity_type": "Human",
  "email": "developer@zoikonex.com",
  "groups": [
    "grp_finance_operators",
    "grp_billing_auditors"
  ],
  "roles": [
    "role_tenant_operator"
  ]
}
```

### Claims Definitions:
* `tenant_id` and `brand_id`: Standard isolation metadata. Downstream microservices parse these claims directly to enforce data sharding filters.
* `groups` and `roles`: Standard RBAC parameters. Allow gateways and services to run static role-membership checks.

---

## 4. RBAC & PBAC Integration Handshake

When a request strikes a downstream microservice API, authorization is resolved statelessly:

```
Ingress Gateway / Resource Service Ingress
      │
      ▼
┌──────────────────────────────────────────────┐
│  Extract JWT from Metadata & Verify Signature │
└──────────────────────────────────────────────┘
      │
      ▼
┌──────────────────────────────────────────────┐
│  Verify Tenant & Brand context scopes matches│
└──────────────────────────────────────────────┘
      │
      ▼
┌──────────────────────────────────────────────┐
│  Stateless RBAC check: Match 'roles' claim   │
└──────────────────────────────────────────────┘
      │
      ▼
┌──────────────────────────────────────────────┐
│  Evaluate PBAC Rules (Subject, URN, Action)  │
└──────────────────────────────────────────────┘
      │
      ▼
┌──────────────────────────────────────────────┐
│  Dynamic Attribute Check (ABAC Evaluation)   │
└──────────────────────────────────────────────┘
```

1. **Token Signature Verification:** Service decrypts the JWT header using the platform JWKS public keys.
2. **Tenant/Brand Routing Validation:** Interceptors verify that inbound metadata isolation headers match the `tenant_id` and `brand_id` claims inside the JWT.
3. **Stateless RBAC Assessment:** Services run quick role checks using the `roles` claims arrays.
4. **Dynamic PBAC/ABAC Evaluation:** If custom fine-grained authorization is required, the service passes the Subject (containing JWT `sub`, `groups`, `roles`, and custom claims) and the requested Resource URN to the AccessEvaluator service, ensuring sub-millisecond execution.
