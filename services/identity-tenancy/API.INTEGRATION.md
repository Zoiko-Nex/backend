# identity-tenancy — Frontend API Integration Guide

Everything the frontend needs to integrate with the identity-tenancy service.
For seeded test credentials and per-endpoint request/response bodies, see
[`seed/SEED.md`](seed/SEED.md). Live API docs: **http://localhost:8080/swagger**.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8080` |
| Protocol | JSON over HTTP/1.1 |
| gRPC `127.0.0.1:50051` | **Loopback only inside the container — not reachable from other services, the host or the browser.** See *gRPC containment* below. |

> The frontend talks **only** to the REST gateway on `:8080`. Ignore gRPC.

### gRPC containment (temporary)

The gRPC services (Tenancy, User, Credential, MachineIdentity,
AuthorizationAdmin, AccessEvaluator, AuditTrail) do not authenticate their
callers yet:

- the server does not verify client certificates;
- no interceptor checks who is calling;
- the tenant is taken from the caller-supplied `x-tenant-id` metadata;
- MachineIdentity RPCs act on whatever service-account id the request names.

Until that is fixed, the gRPC server listens on `127.0.0.1:50051` (the
`GRPC_ADDR` default and the value in both compose files), and port 50051 is
not published. Every RPC stays registered. HTTP on `:8080` is unchanged.

**Operational limitation.** MachineIdentity (`CreateServiceAccount`,
`SuspendServiceAccount`, `IssueAPIKey`, `RevokeAPIKey`, `RegisterOAuthClient`,
`RotateOAuthSecret`) is the only runtime way to create or change service
accounts and OAuth clients; there is no HTTP route for it. It cannot be
reached from outside the container now. The runtime image (`alpine` with
`ca-certificates`, `tzdata` and `wget`) contains no gRPC client, so
`docker exec` into the container is not a provisioning path either. **There
is currently no verified way to provision machine clients at runtime.**
Existing clients are unaffected: they keep obtaining tokens from
`POST /oauth/v1/token` on `:8080`.

Do not work around this by publishing 50051, setting `GRPC_ADDR` to a
non-loopback address, adding a gRPC tool to the image, or attaching a
container to this one's network namespace. Each of those reopens an
unauthenticated administrative path; any interim provisioning procedure
needs Security approval.

**Required before this is lifted.** Machine-client provisioning must go
through an authenticated path:

- the server verifies client certificates (mTLS) and fails closed without them;
- every RPC has an explicit authorization rule, and unlisted RPCs are denied;
- tenant, brand and roles come from a verified principal, never from metadata alone;
- every id-keyed RPC checks that the resource belongs to the caller's tenant.

An authenticated HTTP API for machine identity is an alternative. Only then
may `GRPC_ADDR` leave loopback.

---

## 2. The two headers that matter

| Header | When to send | Format |
|---|---|---|
| `Authorization: Bearer <access_token>` | Every **protected** route | JWT from login / token exchange |
| `X-Tenant-ID: <uuid>` | Every **tenant-scoped** route | Must be a **UUID** (cast to `::uuid` server-side) |
| `X-Brand-ID: <id>` | Optional | Brand context |
| `X-Correlation-ID: <uuid>` | Optional | Echoed back in the response + error body; auto-generated if omitted. **Log it** — it's how backend traces your request. |

Which routes need what is in the table in §6.

---

## 3. Auth flow (read this first)

```
                 ┌─────────────────────────── POST /v1/sessions ──────────────────────────┐
  (email,pwd) ──▶│ 200 → { access_token, refresh_token, session_id, expires_in }          │
   + X-Tenant-ID │ 401 + { error:"MFA_REQUIRED", step_up_token } → go to MFA              │
                 │ 403 + { code:"MFA_ENROLMENT_REQUIRED", step_up_token } → set one up     │
                 │ 401 → bad credentials                                                   │
                 └────────────────────────────────────────────────────────────────────────┘
                                │ MFA_REQUIRED
                                ▼
                 ┌──────────── POST /v1/sessions/mfa  { step_up_token, mfa_code } ─────────┐
                 │ 200 → { access_token, refresh_token, session_id }                       │
                 └────────────────────────────────────────────────────────────────────────┘
                                │ access_token expires (15 min)
                                ▼
                 ┌──────────── POST /v1/sessions/refresh  { refresh_token } ───────────────┐
                 │ 200 → { access_token, refresh_token, expires_in }  (refresh rotates!)   │
                 └────────────────────────────────────────────────────────────────────────┘
```

**Key facts for token handling:**
- `access_token` lifetime is **15 minutes** (`expires_in: 900`). Refresh before/at expiry.
- **Refresh tokens rotate**: each `/refresh` call returns a *new* refresh token and
  invalidates the old one. Always store the latest. Reusing an old one → `401`.
- The JWT carries `tenant_id`, `brand_id`, `roles`, `groups`, `email`, `sub` (user id),
  and `platform_tenant: true` only when the subject (user or service account) belongs
  to the platform tenant. Services honour platform-admin authority only when the
  token has `platform_tenant: true` as well as a platform role, never for a role name alone.
  You can decode it client-side for display, but **never trust it for authz** — the
  server re-checks scopes on every call.

### Setting up a second factor at sign-in

When the tenant requires a second factor and the person has none, a right password
gives 403 `MFA_ENROLMENT_REQUIRED` with a `step_up_token` that lasts 15 minutes. It is
not a session. On the sign-in page:

1. `POST /v1/sessions/mfa/enrol` with the token. Draw `provisioning_uri` as a QR code
   and show `secret` for typing in by hand. Calling it again makes a new secret, and the
   earlier one stops working.
2. `POST /v1/sessions/mfa/activate` with the token and a code from the app. The answer is
   an ordinary session plus `recovery_codes`. Show them and let the person save them
   before going on: they are in this answer only.

After five wrong codes the token is dead and the person signs in again. Someone who
already has a second factor gets 409 `MFA_ALREADY_ENROLLED`, so a password alone never
replaces an authenticator.

### Login example
```js
const res = await fetch(`${BASE}/v1/sessions`, {
  method: "POST",
  headers: { "Content-Type": "application/json", "X-Tenant-ID": TENANT_ID },
  body: JSON.stringify({ email, password }),
});
if (res.status === 401) {
  const body = await res.json();
  if (body.error === "MFA_REQUIRED") {
    /* prompt for MFA code, then POST /v1/sessions/mfa with body.step_up_token */
  } else {
    /* invalid credentials */
  }
}
const { access_token, refresh_token } = await res.json();
```

### Password links

No email ever carries a password. A person chooses it from an emailed link,
`{APP_BASE_URL}/set-password#token=...`. The token is after `#`, so it is in no
server log; only its SHA-256 is stored.

| Link | Sent by | Works for |
|---|---|---|
| Reset | `POST /v1/password-resets` (the person) or `POST /v1/users/{id}/password-reset` (an administrator) | 30 minutes |
| First password | `admin-user` with `send_email`, or `send-credentials` | `INVITE_TTL` |

- **The request always answers 202**, before any work is done, so neither the
  answer nor its timing says whether the account exists. Show the same words
  every time. Only `503 EMAIL_NOT_SET_UP` and `429 BUSY` are about the server.
- **At most 3 links in 30 minutes for one person.** More are dropped silently
  for the public request, and refused with `429 TOO_MANY_LINKS` for an
  administrator. The last link still works. An email that failed is not counted.
- **A link works once.** Using one cancels the person's others.
- **A person with an authenticator also gives its code**, or a recovery code:
  `needs_code` in the check says so. Five wrong codes in 15 minutes: `429`.
- **The new password** has 12 to 72 characters and is not the current one or one of the last five.
- **Saving ends every session of that person.** Refresh tokens stop at once, even
  if Redis is away (`credential.authenticators.sessions_valid_after`). An access
  token already issued runs out within its 15 minutes.
- The person is emailed that the password changed. Both steps are in the audit
  trail (`PASSWORD_RESET_REQUESTED`, `PASSWORD_RESET_COMPLETED`) and are published as
  `identity.password_reset.requested.v1` and `identity.password_reset.completed.v1`.
- Off until `SMTP_HOST` and `APP_BASE_URL` are both set; the server says so at start.
- Someone who lost both the password and the authenticator with its recovery
  codes cannot get back in with a link. There is no route for that yet.

---

## 4. Error handling — one consistent envelope

Every non-2xx response is shaped like this:

```json
{
  "code": "UNAUTHORIZED",
  "message": "Invalid email or password.",
  "details": {},
  "correlation_id": "f1e2d3c4-…",
  "retryable": false
}
```

Branch on **`code`**, show **`message`**, log **`correlation_id`**, and only auto-retry
when **`retryable: true`**.

| HTTP | `code` | What the frontend should do |
|---|---|---|
| 400 | `INVALID_REQUEST` / `BAD_REQUEST` / `INVALID_INPUT` | Fix the request — bad JSON, missing field, or missing `X-Tenant-ID`. |
| 401 | `UNAUTHORIZED` | Token missing/expired/invalid → re-auth or refresh. (Also bad credentials at login.) |
| 401 | `MFA_REQUIRED` (note: in `error`, not `code`) | Start the MFA step-up flow. |
| 401 | `MFA_FAILED` | Wrong MFA code. |
| 403 | `MFA_ENROLMENT_REQUIRED` | Set up an authenticator on the sign-in page, see §3. |
| 403 | `UNAUTHORIZED` | Authenticated but lacks the required scope. Don't retry. |
| 404 | `NOT_FOUND` | Resource (e.g. group) doesn't exist. |
| 423 | `ACCOUNT_LOCKED` | Too many failed logins — tell the user to wait. |
| 500 | `INTERNAL_ERROR` | Transient (`retryable:true`) — retry with backoff, then surface. |

---

## 5. Scopes (403s)

Protected routes require a scope carried in the JWT's `roles`. The seeded users have
`role_tenant_admin`, which satisfies all routes. If you build a real login against
non-admin users, expect `403` on routes whose scope they lack:

| Route | Required scope |
|---|---|
| `POST /v1/tenants` | `platform:admin:write` |
| `GET /v1/tenants` | `platform:admin:read` |
| `PATCH /v1/tenants/{id}` | `platform:admin:write` |
| `POST /v1/tenants/{id}/admin-user` | `platform:admin:write` |
| `POST /v1/brands` | `tenant:brand:write` |
| `GET /v1/brands` | `tenant:brand:read` |
| `GET /v1/brands/{id}/setup` | `tenant:brand:read` |
| `POST /v1/brands/{id}/setup` | `tenant:brand:write` |
| `POST /v1/brands/{id}/setup/{setup_id}/approve`, `/reject` | `tenant:brand:approve` |
| `POST /v1/brand-setup-rule` | `tenant:brand:approve` |
| `GET /v1/brands/{id}/selling` | any valid token of the tenant |
| `POST /v1/brands/{id}/selling` | `tenant:brand:approve` |
| `POST /v1/users` | `tenant:user:create` |
| `POST /v1/users/invite` | `tenant:user:create` |
| `GET /v1/users` | `tenant:user:read` |
| `POST /v1/users/{id}/suspend`, `/restore`, `/mfa/disable` | `tenant:user:manage` |
| `GET /v1/sessions` | `user:session:read` |
| `POST /v1/roles` | `tenant:auth:write` |
| `GET /v1/roles` | `tenant:auth:read` |
| `GET /v1/permissions` | `tenant:auth:read` |
| `GET /v1/roles/{id}/permissions` | `tenant:auth:read` |
| `PUT /v1/roles/{id}/permissions` | `tenant:policy:write` |
| `POST /v1/roles/{id}/members` | `tenant:auth:write` |
| `GET /v1/roles/{id}/members` | `tenant:auth:read` |
| `DELETE /v1/roles/{id}/members/{userId}` | `tenant:auth:write` |
| `POST /v1/policies` | `tenant:policy:write` |
| `POST /v1/groups` | `tenant:group:write` |
| `GET /v1/groups` | `tenant:group:read` |
| `GET /v1/groups/{id}/permissions` | `tenant:group:read` |
| `PUT /v1/groups/{id}/permissions` | `tenant:policy:write` |
| `POST /v1/groups/{id}/members` | `tenant:group:write` |
| `GET /v1/groups/{id}/members` | `tenant:group:read` |
| `DELETE /v1/groups/{id}/members/{userId}` | `tenant:group:write` |
| `GET /v1/audit-trails` | `tenant:audit:read` |

**Reserved names and platform actions.** Role names and allowed action patterns are copied into the token's `roles` claim, and services read some of those strings as admin authority. So, outside the platform tenant:

- `POST /v1/roles` returns **400 `RESERVED_ROLE_NAME`** for `role_platform_admin`, `Platform Owner`, `role_tenant_admin`, `Tenant Admin`, `super_admin`, `superadmin` or `*` (case-insensitive).
- `POST /v1/policies`, `PUT /v1/roles/{id}/permissions` and `PUT /v1/groups/{id}/permissions` return **403 `PLATFORM_ACTION_NOT_ALLOWED`** for an allow rule whose action starts with `*` or `platform:`, or is one of those names. The full `*`/`*` wildcard still needs a tenant or platform admin caller on all three routes (403 `UNAUTHORIZED` otherwise).
- At login and refresh, any such role name or action already stored for a user is left out of the token and logged as a warning.
- A `client_credentials` token's `roles` are the client's allowed scopes, filtered the same way: any such scope is left out of the token and logged. Registering an OAuth client whose allowed scopes include one of the reserved names is refused for every tenant.

---

## 6. Endpoint matrix

| Method & Path | Bearer? | `X-Tenant-ID`? | Body | Success |
|---|:---:|:---:|---|---|
| `POST /v1/sessions` | – | ✅ | `{email, password, device_fingerprint?}` | 200 tokens |
| `POST /v1/sessions/mfa` | – | – | `{step_up_token, mfa_code}` | 200 tokens |
| `POST /v1/sessions/mfa/enrol` | – | – | `{step_up_token}` | 200 `{secret, provisioning_uri, issuer, account}` · 401 `MFA_CHALLENGE_EXPIRED` · 403 `ACCOUNT_NOT_ACTIVE`, `TENANT_NOT_ACTIVE` · 409 `MFA_ALREADY_ENROLLED`. See §3 |
| `POST /v1/sessions/mfa/activate` | – | – | `{step_up_token, code, device_fingerprint?}` | 200 tokens and `recovery_codes` · 401 `MFA_INVALID_CODE`, `MFA_CHALLENGE_EXPIRED` · 409 `MFA_NO_PENDING_ENROLMENT`, `MFA_ALREADY_ENROLLED` · 429 `MFA_TOO_MANY_ATTEMPTS` |
| `POST /v1/me/step-up` | ✅ | – | `{code, purpose}` | 200 `{step_up_token, expires_in}` · 403 `MFA_INVALID_CODE` · 409 `MFA_NOT_ENROLLED` · 429 after five wrong codes in 15 minutes. Confirms one kind of action (`billing.write-off`, `identity.staff-second-factor`) for five minutes: send the token as `X-Step-Up-Token` to that service. It is not a session |
| `GET /v1/me/notification-reads` | yes | – | – | 200 `{keys: [...]}`: the notifications the person has read in the last 180 days. The notifications are the open tasks of each domain, read there by the console; this service only keeps their keys |
| `POST /v1/me/notification-reads` | yes | – | `{keys: [...]}` | 204. 1 to 200 keys of the form `kind:id` or `kind:id:state`. Never put text or personal details in a key: it is refused with 400 |
| `POST /v1/sessions/refresh` | – | – | `{refresh_token}` | 200 tokens |
| `GET /v1/sessions` | ✅ | – | – | 200 `{sessions:[…]}` |
| `POST /v1/tenants` | ✅ | – | `{name, domain_suffix, brand_name, brand_code}` | 201 |
| `GET /v1/tenants` | ✅ | – | – | 200 `{tenants:[…]}` — platform-wide, not tenant-scoped |
| `PATCH /v1/tenants/{id}` | ✅ | – | `{action: ACTIVATE\|SUSPEND\|REACTIVATE\|ARCHIVE, reason?}` | 200 |
| `POST /v1/tenants/{id}/admin-user` | ✅ | – | `{email, full_name, brand_id, password?, send_email?}` | 201 `{user_id, email, tenant_id, status, email_sent}`. `send_email` emails a link to choose a password; without it `password` is required |
| `POST /v1/tenants/{id}/send-credentials` | yes | – | `{email}` | 200 `{status, email, sent_at}`. Emails that person a link to choose a password. A `password` in the body is ignored |
| `GET /v1/tenants/resolve?domain=` | – | – | – | 200 `{tenant_id, name, status}` — public, used to resolve a tenant slug before login |
| `POST /v1/users` | ✅ | ✅ | `{email, full_name, brand_id}` | 201 |
| `POST /v1/users/invite` | ✅ | ✅ | `{email, full_name, brand_id?}` | 201 `{invite_id, status, expires_at}` |
| `POST /v1/invites/accept` | – | – | `{token, password, full_name?}` | 201 `{user_id, status}` |
| `POST /v1/users/{id}/password-reset` | yes | yes | – | 200 `{status, email, sent_at}`, never the link · 404 · 409 `ACCOUNT_NOT_ACTIVE` · 429 `TOO_MANY_LINKS` · 502 `MAIL_DELIVERY_FAILED` · 503 `EMAIL_NOT_SET_UP`. Needs `tenant:user:create` |
| `POST /v1/users/{id}/suspend` | yes | yes | `{reason}` | 200 `{user_id, status}`. The person cannot sign in, refresh or use a password link, and this service refuses their access token. Other services accept it until it expires, at most 15 minutes · 400 `REASON_REQUIRED` · 403 `OWN_ACCOUNT`, `ADMINISTRATOR_REQUIRED` (only an administrator may change an administrator) · 404 · 409 `ACCOUNT_STATUS_CHANGED` |
| `POST /v1/users/{id}/restore` | yes | yes | – | 200 `{user_id, status}`. Sessions from before stay ended. Same errors |
| `POST /v1/users/{id}/mfa/disable` | yes | yes | – | 200 `{user_id, status}`. For a lost authenticator: removes it and its recovery codes, and ends the person's sessions. Needs `X-Step-Up-Token` for `identity.staff-second-factor` · 403 `STEP_UP_REQUIRED` · 409 `MFA_NOT_ENROLLED`. Where the tenant requires a second factor, the person sets up a new one at their next sign-in |
| `POST /v1/password-resets` | – | yes | `{email}` | 202 always, see *Password links* in §3 |
| `POST /v1/password-resets/check` | – | – | `{token}` | 200 `{email, needs_code, platform}` · 410 `LINK_INVALID`. Does not use the link up |
| `POST /v1/password-resets/confirm` | – | – | `{token, password, mfa_code?}` | 200 `{status, platform}` · 400 `PASSWORD_REFUSED` · 401 `MFA_REQUIRED`, `MFA_INVALID_CODE` · 409 `PASSWORD_USED_BEFORE` · 410 `LINK_INVALID` · 429 |
| `GET /v1/users` | ✅ | ✅ | – | 200 `{users: [{user_id, email, full_name, status, has_second_factor, created_at}], total}` |
| `POST /v1/roles` | ✅ | ✅ | `{name, description}` | 201 `{role_id, name, created_at}` |
| `GET /v1/roles` | ✅ | ✅ | – | 200 `{roles:[…]}` |
| `GET /v1/permissions` | ✅ | ✅ | – | 200 `{permissions:[…]}` — catalog (`{id, name, action, resource_pattern, group_label, description}`), global reference data. **Response is caller-filtered**: entries with `group_label == "platform"` (tenant provisioning, cross-tenant listing) are omitted unless the caller holds `role_platform_admin`/"Platform Owner" — a tenant's own role editor must never see, let alone offer, platform-only actions. |
| `GET /v1/roles/{id}/permissions` | ✅ | ✅ | – | 200 `{role_id, rules:[…]}` |
| `PUT /v1/roles/{id}/permissions` | ✅ | ✅ | `{rules:[…]}` | 200 `{role_id, rules:[…]}` |
| `POST /v1/roles/{id}/members` | ✅ | – | `{user_id}` | 200 `{role_id, user_id, status}` |
| `GET /v1/roles/{id}/members` | ✅ | – | – | 200 `{role_id, user_ids:[…]}` |
| `DELETE /v1/roles/{id}/members/{userId}` | ✅ | – | – | 200 `{role_id, user_id, status}` |
| `POST /v1/policies` | ✅ | ✅ | `{subject_id, subject_type, rules:[…]}` | 201 `{policy_id, subject_id, status}` — see §8 gotcha on wildcard rules |
| `POST /v1/groups` | ✅ | ✅ | `{name}` | 201 `{group_id, name, created_at}` |
| `GET /v1/groups` | ✅ | ✅ | – | 200 `{groups:[…]}` |
| `GET /v1/groups/{id}/permissions` | ✅ | ✅ | – | 200 `{group_id, rules:[…]}` |
| `PUT /v1/groups/{id}/permissions` | ✅ | ✅ | `{rules:[…]}` | 200 `{group_id, rules:[…]}` |
| `POST /v1/groups/{id}/members` | ✅ | – | `{user_id}` | 200 / 404 — rejects ServiceAccount ids, see §8 |
| `GET /v1/groups/{id}/members` | ✅ | – | – | 200 `{group_id, user_ids:[…]}` |
| `DELETE /v1/groups/{id}/members/{userId}` | ✅ | – | – | 200 `{group_id, user_id, status}` |
| `GET /v1/audit-trails?actor_id=&event_type=&start_time=&end_time=&limit=&cursor=` | ✅ | ✅ | – | 200 `{audit_trails:[…], next_cursor}` — 409 `AUDIT_CHAIN_TAMPERED` if the hash chain fails verification, see §8 |
| `GET /.well-known/openid-configuration` | – | – | – | 200 |
| `GET /oauth/v1/jwks` | – | – | – | 200 |
| `GET /oauth/v1/authorize` | – | – | query `redirect_uri,state` | 302 |
| `POST /oauth/v1/token` | – | – | form: `grant_type`,… | 200 |

> **`orders:fulfil_manual`** (migration 000017) is catalogued for another
> service: order-management-provisioning's manual fulfilment queue
> (`/v1/manual-tasks`, issue #68) requires this exact action in the token's
> `roles` claim. Grant it to named internal operations staff through a role or
> group permission rule `{"effect":"allow","action_pattern":"orders:fulfil_manual","resource_pattern":"*"}`.
> A wildcard (`*`) policy does not confer it: wildcard holders are issued
> `role_tenant_admin`/`role_platform_admin` instead, which that queue
> deliberately refuses.

> `subject_id`, `user_id`, and `brand_id` in bodies must be **UUIDs**.

---

### Brand setup

The companies, contacts and terms behind a brand. Each change is a new version and takes effect only when approved.

| Method & Path | Body | Answer |
|---|---|---|
| `GET /v1/brands/{id}/setup` | – | 200 `{in_force, proposed, earlier, missing, rule, selling}` |
| `POST /v1/brands/{id}/setup` | `{content: {companies, contacts, documents}, reason}` | 201 the proposal · 409 when another waits |
| `POST /v1/brands/{id}/setup/{setup_id}/approve` | `{note}` | 200 · 403 `SECOND_PERSON_REQUIRED` · 409 when decided |
| `POST /v1/brands/{id}/setup/{setup_id}/reject` | `{note}` (needed) | 200 |
| `POST /v1/brand-setup-rule` | `{second_person_required, reason}` | 200. For the whole tenant; `true` until it is set |
| `GET /v1/brands/{id}/selling` | – | 200 `{can_sell}`. Any valid token of the brand's tenant; the tenant is the token's |
| `POST /v1/brands/{id}/selling` | `{setup_required, reason}` | 200. Scope `tenant:brand:approve`. `false` until it is set |

- `GET /v1/brands/{id}/terms` is for services only: scope `platform:brand-terms:read` and `X-Tenant-ID`. It answers
  `{seller, documents}`, the documents that apply today (UTC). A version approved for a later day leaves the earlier one in use.
- `companies`: `SELLER`, `PROVIDER`, `MERCHANT`, `CARRIER_CONTRACT`, `DATA_CONTROLLER`, each `{legal_name, address, registration, proof}`.
  They are separate on purpose: the company that signed with the carrier is not assumed to be the seller.
- `contacts`: `SUPPORT`, `BILLING`, `LEGAL_NOTICES`, `PRIVACY`, each `{phone, email}`.
- `documents`: `TERMS`, `PRIVACY_NOTICE`, `REFUND_POLICY`, `ACCEPTABLE_USE`, each `{version, url, effective_from}`.
- `missing` lists what the setup in force lacks, such as `company:MERCHANT`.
- With `setup_required: true`, `can_sell` is `false` until `selling.not_ready` in the setup is empty: nothing is missing and every
  document already applies today. Ordering asks before each new sale. Bill details, the email sender and the carrier connection are
  kept by other services and are not part of this check.
- A platform super admin approves alone. Every step is in the audit trail with its content.
- Bills take the seller from billing's bill details, not from here. The console warns when the two differ.

## 7. CORS

The server allows origins from `ALLOWED_ORIGINS` (default **`http://localhost:3000`**).
If your dev server runs elsewhere, ask backend to add it, or set:

```
ALLOWED_ORIGINS=http://localhost:3000,http://localhost:5173
```

Credentials are allowed (`Access-Control-Allow-Credentials: true`) and the allowed
request headers include `Authorization, Content-Type, X-Tenant-ID, X-Brand-ID,
X-Correlation-ID`. Preflight (`OPTIONS`) is handled automatically.

---

## 7a. Configuration (backend env vars)

These are backend-only environment variables (see `internal/config/config.go` and
`.env.example`) — the frontend doesn't set them, but it's useful context when a
route behaves unexpectedly (e.g. CORS rejecting your origin, or a fresh
environment missing the platform tenant).

| Variable | Required | Default | Purpose |
|---|:---:|---|---|
| `HTTP_ADDR` | No | `:8080` | REST gateway listen address. |
| `GRPC_ADDR` | No | `127.0.0.1:50051` | gRPC listen address. Must stay on loopback until gRPC authenticates callers — see *gRPC containment* in §1. |
| `ALLOWED_ORIGINS` | No | `http://localhost:3000` | Comma-separated CORS allowlist — see §7. |
| `POSTGRES_DSN` | **Yes** | — | Primary DB connection string. Service fails to start if unset/invalid. |
| `ALLOW_INSECURE_DB` | No | `false` | Local-dev-only escape hatch to allow `sslmode=disable`. |
| `REDIS_ADDR` | No | `localhost:6379` | Redis host:port. |
| `REDIS_PASSWORD` | No | *(empty)* | Redis auth password. |
| `KAFKA_BROKERS` | No | *(none)* | Comma-separated Kafka brokers for the transactional outbox relay. |
| `POLICY_HMAC_KEY` | No | `change-me-in-production` | Signs access-policy records. The default is insecure — must be overridden outside local dev. |
| `BOOTSTRAP_SUPERADMIN_*`, `BOOTSTRAP_PLATFORM_*` | No | see [`BOOTSTRAP.md`](BOOTSTRAP.md) | Opt-in platform super-admin reconciliation on startup. Full details, preconditions and fail-closed behavior are documented in `BOOTSTRAP.md` — not duplicated here. |
| `SMTP_HOST` | No | *(empty)* | SMTP server host for outbound mail (invites, password links). **Empty ⇒ nothing is sent**, and password links are off. |
| `SMTP_PORT` | No | `465` | SMTP port. |
| `SMTP_USE_TLS` | No | `true` | `true` ⇒ implicit TLS (465); `false` ⇒ STARTTLS (typically 587). |
| `SMTP_USERNAME` / `SMTP_PASSWORD` | No | *(empty)* | SMTP auth credentials. Never commit a real password. |
| `SMTP_FROM_ADDRESS` | No | `info@zoikonex.com` | Envelope + header `From` address. |
| `SMTP_FROM_NAME` | No | `ZoikoNex` | Display name on outbound mail; also the org name shown in invite emails. |
| `APP_BASE_URL` | Yes in deployments | `http://localhost:3000` | Tenant sign-in origin used to build invite and password links (`/accept-invite`, `/set-password`). Unset, password links are off. Production compose sets `https://zoikonex.com`; `app.zoikonex.com` serves only the super-admin console. |
| `INVITE_TTL` | No | `72h` | How long an invite, and the link to a first password, stays valid (Go duration). |

A ready-to-copy template with placeholder values lives at
[`.env.example`](.env.example).

---

## 7b. Personal data vault (ZN-ADR-013)

Names, email, phone, address and identity numbers live here, encrypted. Other
services keep the returned `pii_token`. **Services only:** the caller must be a
service account of the platform tenant (client credentials) holding exactly the
scope; administrators and browsers get `403`. `X-Tenant-ID` names the customer's tenant.

| Route | Scope | Answer |
|---|---|---|
| `POST /v1/pii/store` `{brand_id, subject_id, fields}` | `platform:pii:store` | `201 {pii_token, status}` |
| `POST /v1/pii/search` `{field, value, requested_by}` | `platform:pii:search` | `200 {pii_tokens}`, 200 at most, never a detail |
| `GET /v1/pii/{token}?purpose=` | `platform:pii:read:<purpose>` | `200 {pii_token, fields}` |
| `GET /v1/pii/{token}/status` | `platform:pii:store` | `200 {status}`: `ACTIVE` or `SHREDDED` |
| `DELETE /v1/pii/{token}?reason=ERASURE_REQUEST&evidence_id=` | `platform:pii:erase` | `200 {status: SHREDDED}` |

- `subject_id` is the UUID of the person or company. Everything stored under it is
  erased together. A changed detail is stored again and gets a new token; the
  earlier token keeps the earlier detail.
- Fields: `first_name`, `middle_name`, `last_name`, `legal_name`, `email`, `phone`,
  `address_line_1`, `address_line_2`, `city`, `state`, `postal_code`, `country_code`,
  `date_of_birth`, `nationality`, `place_of_birth`, `tax_id`, `national_id`.
- A purpose returns only its own fields:

| Purpose | Fields |
|---|---|
| `billing` | names, address |
| `security_alert`, `service_message` | email, phone |
| `customer_care`, `dispute` | names, email, phone, address |
| `kyc`, `regulatory` | all |

- Search: `field` is `name`, `email` or `phone`. An email or phone must be whole; a US
  number may leave out the 1. For a name, every word given must be in the name, whole;
  capitals and accents do not matter. Earlier details are found too: the caller keeps
  only the tokens it still uses. The index holds digests keyed by Vault
  (`pii-index-<tenant>`), is deleted with the subject, and each search is written to the
  audit trail (`PII_SEARCHED`) without what was searched for. Do not rotate that key.
- Every read is written to the audit trail (`PII_READ`) before it is answered. If it
  cannot be written, nothing is returned.
- Erasing cannot be undone. It publishes `identity.subject.erased.v1`.
- Errors: `410 SHREDDED`, `404 NOT_FOUND`, `503 KEY_SERVICE_UNAVAILABLE` (Vault is
  sealed or unreachable: nothing was read or changed), `503 PII_VAULT_NOT_CONFIGURED`.

**Setup per environment** (once, by the holder of Vault's root or admin token):

1. `vault secrets enable transit`
2. `vault audit enable file file_path=stdout`, so Vault records every key use.
3. Write this policy as `identity-pii`:
   ```
   path "transit/keys/pii-*"    { capabilities = ["create", "read", "update", "delete"] }
   path "transit/encrypt/pii-*" { capabilities = ["update"] }
   path "transit/decrypt/pii-*" { capabilities = ["update"] }
   path "transit/hmac/pii-*"    { capabilities = ["update"] }
   ```
4. `vault token create -policy=identity-pii -period=768h` and set the result as
   `PII_VAULT_TOKEN`, with `VAULT_ADDR`. The service renews it.
5. Back up Vault's storage. **If Vault's data is lost, every stored detail is lost.**
   Keep its backups for no longer than the erasure deadline: a restored backup
   would bring an erased subject's key back.

**Not proven yet:** the calls to Vault are tested against a test double that follows
the documented API, not against a running Vault. After step 4, store, read and
erase one made-up subject before any customer's details go in.

## 8. Gotchas / things that will surprise you

1. **JWTs do not survive a backend restart.** The RS256 signing key is regenerated on
   every startup, so all previously issued tokens become invalid and `/oauth/v1/jwks`
   changes. In dev, re-login after a backend restart. Always verify against the *live*
   JWKS endpoint, never a cached key.
2. **`X-Tenant-ID` must be a UUID** — sending a friendly string (e.g. `acme`) → `400`.
3. **Refresh rotates** — store the new `refresh_token` from every refresh response.
4. **`device_fingerprint` is optional** on login but recommended (ties the session to a device).
5. **MFA is TOTP** (authenticator app) with one-time recovery codes; a user with MFA enrolled gets `401 MFA_REQUIRED` and a step-up token at login.
6. **`GET /v1/sessions`** lists the signed-in user's own sessions.
7. **OAuth `/oauth/v1/token`** expects **form-encoded** bodies
   (`application/x-www-form-urlencoded`), not JSON, for `client_credentials`.
8. **`POST /v1/policies` rejects wildcard grants from non-admins.** A rule with
   `action_pattern: "*"` and `resource_pattern: "*"` grants full admin-equivalent
   access. Only a caller whose own JWT already carries `role_tenant_admin` or
   `role_platform_admin` may create one — anyone else gets `403 UNAUTHORIZED`.
   Scoped rules (e.g. `billing:*`) have no such restriction.
9. **Groups only ever contain human Users.** `POST /v1/groups/{id}/members` and
   `POST /v1/roles/{id}/members` both take a `user_id`, but passing a
   ServiceAccount's id to the groups endpoint returns an error — service
   accounts get access via a policy bound directly to them
   (`POST /v1/policies` with `subject_type: "ServiceAccount"`), never via
   group membership.
10. **`X-Tenant-ID` must match your own JWT's tenant — unless you're a platform
    admin.** Every tenant-scoped route (users, roles, groups, policies,
    audit-trails) checks that the `X-Tenant-ID` header equals the caller's own
    `tenant_id` claim. A regular tenant user sending a different tenant's UUID
    gets `403 UNAUTHORIZED`. The one exception is `role_platform_admin`
    (the platform console), which may set `X-Tenant-ID` to any tenant to
    view/manage that tenant's data — `role_tenant_admin` does **not** get this
    exception, since it is by definition scoped to the admin's own tenant.
11. **`GET /v1/audit-trails` fails closed on a broken hash chain.** If any
    row's signature doesn't verify against its true predecessor, the whole
    request returns `409 AUDIT_CHAIN_TAMPERED` rather than silently serving
    data that may have been altered. This can only happen from a direct DB
    edit outside the normal write path; it does not affect writing new audit
    rows, only reading history. Tampering with the single oldest row in a
    given page is not detectable this way (no predecessor within that page
    to check it against) — a real gap, not a bug in this check.

---

## 9. Smoke-test before you start

To confirm the backend + seed are healthy before integrating:

```bash
cd services/identity-tenancy
go run ./cmd/server &
bash ./scripts/smoke_test.sh    # expect: ✔ All 27 endpoint checks passed.
```

Seeded login to try immediately: `admin@acme.com` / `SecurePassword123`
(tenant `1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d`). Full list in
[`seed/SEED.md`](seed/SEED.md).
