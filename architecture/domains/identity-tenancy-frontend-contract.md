# ZoikoNex Identity & Tenancy Frontend Integration Contract

This contract defines all HTTP REST/Gateway endpoints exposed to frontend engineering teams. All routes are proxied through the API Gateway, which maps REST formats into internal gRPC payloads.

---

## 1. Authentication APIs

### A. User Interactive Login
* **Method:** `POST`
* **URI:** `/api/v1/auth/login`
* **Purpose:** Authenticates a physical user using credentials and returns active session JWTs.
* **Request Contract:**
  ```json
  {
    "email": "user@zoikonex.com",
    "password": "SecurePassword123",
    "device_fingerprint": "browser-chrome-windows-12345"
  }
  ```
* **Response Contract (Success - HTTP 200):**
  ```json
  {
    "session_id": "ses_4f849a9b-dc7c-47bc-98de-126db7819cde",
    "access_token": "eyJhbGciOiJSUzI1NiIs...",
    "refresh_token": "ref_9f8e7d6c-5b4a-3f2e-1d0c...",
    "expires_in": 900
  }
  ```
* **Response Contract (MFA Challenge Required - HTTP 401):**
  ```json
  {
    "error": "MFA_REQUIRED",
    "step_up_token": "sut_a1b2c3d4e5f6...",
    "message": "Multifactor challenge authentication required."
  }
  ```
* **Authorization Requirement:** Anonymous (Requires valid `x-tenant-id` and `x-brand-id` metadata headers).

---

### B. Submit MFA Verification Token
* **Method:** `POST`
* **URI:** `/api/v1/auth/mfa/verify`
* **Purpose:** Validates the step-up MFA token and completes session creation.
* **Request Contract:**
  ```json
  {
    "step_up_token": "sut_a1b2c3d4e5f6...",
    "mfa_code": "564890"
  }
  ```
* **Response Contract (Success - HTTP 200):**
  ```json
  {
    "session_id": "ses_4f849a9b-dc7c-47bc-98de-126db7819cde",
    "access_token": "eyJhbGciOiJSUzI1NiIs...",
    "refresh_token": "ref_9f8e7d6c-5b4a-3f2e-1d0c..."
  }
  ```
* **Authorization Requirement:** Anonymous.

---

### C. Rotate Session Token (Refresh Token)
* **Method:** `POST`
* **URI:** `/api/v1/auth/refresh`
* **Purpose:** Exchanges an active refresh token for a new access token using RTR (Refresh Token Rotation).
* **Request Contract:**
  ```json
  {
    "refresh_token": "ref_9f8e7d6c-5b4a-3f2e-1d0c..."
  }
  ```
* **Response Contract (HTTP 200):**
  ```json
  {
    "access_token": "eyJhbGciOiJSUzI1NiIs...",
    "refresh_token": "ref_new_token_7a8b9c...",
    "expires_in": 900
  }
  ```
* **Authorization Requirement:** Anonymous.

---

## 2. Tenant & Brand Management APIs

### A. Provision New Tenant
* **Method:** `POST`
* **URI:** `/api/v1/admin/tenants`
* **Purpose:** Platform Owner Provisions a new client Tenant and initial Brand.
* **Request Contract:**
  ```json
  {
    "name": "Acme Telecom Corporation",
    "domain_suffix": "acme.zoikonex.com",
    "brand_name": "Acme Mobile",
    "brand_code": "acme-mobile"
  }
  ```
* **Response Contract (HTTP 201):**
  ```json
  {
    "tenant_id": "ten_1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d",
    "brand_id": "brnd_9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c",
    "status": "Provisioned",
    "created_at": "2026-06-02T16:06:15Z"
  }
  ```
* **Authorization Requirement:** Restricted to `Platform Owner` (`scope: platform:admin`). Enforces dynamic `idempotency-key` checking.

---

## 3. User Management APIs

### A. Onboard New Tenant User
* **Method:** `POST`
* **URI:** `/api/v1/users`
* **Purpose:** Registers a human user under the active Tenant context.
* **Request Contract:**
  ```json
  {
    "email": "engineer@acme.com",
    "full_name": "Jane Doe",
    "brand_id": "brnd_9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c"
  }
  ```
* **Response Contract (HTTP 201):**
  ```json
  {
    "user_id": "usr_9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d",
    "email": "engineer@acme.com",
    "status": "Registered",
    "created_at": "2026-06-02T16:06:15Z"
  }
  ```
* **Authorization Requirement:** `Tenant Admin` (`scope: tenant:user:create`).

---

### B. List Users (Cursor Paginated)
* **Method:** `GET`
* **URI:** `/api/v1/users`
* **Purpose:** Fetches a list of active Tenant users.
* **Parameters:** `limit=20`, `cursor=base64Token`
* **Response Contract (HTTP 200):**
  ```json
  {
    "users": [
      {
        "user_id": "usr_9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d",
        "email": "engineer@acme.com",
        "full_name": "Jane Doe",
        "status": "Active"
      }
    ],
    "next_page_token": "eyJwYWdlIjIyLCJ1c..."
  }
  ```
* **Authorization Requirement:** `Tenant Admin` or `Brand Admin`.

---

## 4. Session Management APIs

### A. List Active Sessions
* **Method:** `GET`
* **URI:** `/api/v1/sessions`
* **Purpose:** Returns a list of active interactive logins for the authenticated user.
* **Response Contract (HTTP 200):**
  ```json
  {
    "sessions": [
      {
        "session_id": "ses_4f849a9b-dc7c-47bc-98de-126db7819cde",
        "device_fingerprint": "browser-chrome-windows-12345",
        "expires_at": "2026-06-03T16:06:15Z",
        "is_current": true
      }
    ]
  }
  ```
* **Authorization Requirement:** Valid User Access Token required (`scope: user:session:read`).

---

## 5. Authorization Management APIs

### A. Create Dynamic Custom Role
* **Method:** `POST`
* **URI:** `/api/v1/roles`
* **Purpose:** Tenant Admin creates a new custom business Role in the database.
* **Request Contract:**
  ```json
  {
    "name": "acme_billing_auditor",
    "description": "Custom role for checking invoices and accounting logs."
  }
  ```
* **Response Contract (HTTP 201):**
  ```json
  {
    "role_id": "role_acme_billing_auditor_uuid",
    "name": "acme_billing_auditor",
    "created_at": "2026-06-02T16:06:15Z"
  }
  ```
* **Authorization Requirement:** `Tenant Admin` (`scope: tenant:auth:write`).

---

### B. Map dynamic AccessPolicy
* **Method:** `POST`
* **URI:** `/api/v1/policies`
* **Purpose:** Maps specific PBAC rules to a subject (User or Group).
* **Request Contract:**
  ```json
  {
    "subject_id": "usr_9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d",
    "subject_type": "User",
    "rules": [
      {
        "effect": "Allow",
        "action": "telecom:billing:invoice:read",
        "resource": "urn:zoikonex:billing:acme:*",
        "condition": "{\"equals\": {\"subject.attributes.department\": \"billing\"}}"
      }
    ]
  }
  ```
* **Response Contract (HTTP 201):**
  ```json
  {
    "policy_id": "pol_987654321_uuid",
    "subject_id": "usr_9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d",
    "status": "Active",
    "signature": "hmac_signature_verification_hash"
  }
  ```
* **Authorization Requirement:** `Tenant Admin` (`scope: tenant:policy:write`). Enforces step-up authentication.

---

### C. Manage Group Membership
* **Method:** `POST`
* **URI:** `/api/v1/groups/:id/members`
* **Purpose:** Adds a user to a group boundary.
* **Request Contract:**
  ```json
  {
    "user_id": "usr_9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"
  }
  ```
* **Response Contract (HTTP 200):**
  ```json
  {
    "group_id": "grp_finance_operators_uuid",
    "user_id": "usr_9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d",
    "status": "Linked"
  }
  ```
* **Authorization Requirement:** `Tenant Admin` (`scope: tenant:group:write`).
