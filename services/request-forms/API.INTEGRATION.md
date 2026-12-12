# request-forms — Frontend API Integration Guide

Everything the frontend needs to integrate with the Request-a-Demo service.
For seeded test data, see [`seed/SEED.md`](seed/SEED.md).

This service owns the **marketing lead capture** for the public `request-a-demo`
page. **Submitting** a form is public and unauthenticated: there is no JWT and no
tenant context. **Reading** submissions (every `GET`) needs a token; see §2. On every submission it:

1. Persists the submission to `request_forms.demo_requests` (data is saved first).
2. Sends an admin notification e-mail to `ADMIN_EMAIL` (default `admin@zoikonex.com`).
3. Records the outcome on the row: `mail_status = SENT`, or `mail_status = NOT_SENT`
   with `mail_error` explaining why the notification could not be delivered.

A mail failure never fails the submission — the lead is always kept.

---

## 1. Connection

| | Value |
|---|---|
| REST base URL (dev) | `http://localhost:8099` |
| REST base URL (prod) | `https://forms.api.zoikonex.com` |
| Protocol | JSON over HTTP/1.1 |

---

## 2. Headers / Auth

**Submit (`POST`) routes are public**: no authentication.

**Read (`GET`) routes need `Authorization: Bearer <identity-tenancy access token>`.**
Submissions hold names, work emails, phone numbers, messages and résumés, and
belong to the platform rather than a tenant. The caller must hold a platform
admin role (`role_platform_admin`, `Platform Owner`, `super_admin`) or the
`platform:forms:read` scope. A tenant admin is not enough. No token or an
invalid one gets `401 UNAUTHORIZED`; a valid token without the role or scope
gets `403 INSUFFICIENT_SCOPE`. (Until 2026-12-10 these routes were open to anyone.)

| Header | Required | Notes |
|---|---|---|
| `Content-Type: application/json` | Yes (POST) | Request body is JSON. |
| `Authorization: Bearer …` | Yes (GET) | Verified against `IDENTITY_JWKS_URL`. |
| `X-Correlation-ID` | No | Echoed back; auto-generated if omitted. |

No `X-Tenant-ID` or `Idempotency-Key` headers are used.

---

## 3. Endpoint Matrix

| Method | Path | Purpose |
|---|---|---|
| `POST` | `/v1/demo-requests` | Submit a demo request. Saves data + notifies admin. |
| `GET`  | `/v1/demo-requests?mail_status=&limit=` | List submissions (internal/ops). |
| `GET`  | `/v1/demo-requests/{id}` | Fetch a single submission. |
| `POST` | `/v1/press-media` | Submit a press / media inquiry. Saves data + notifies admin. |
| `GET`  | `/v1/press-media?mail_status=&limit=` | List press / media inquiries (internal/ops). |
| `GET`  | `/v1/press-media/{id}` | Fetch a single press / media inquiry. |
| `POST` | `/v1/contact-us` | Submit a contact-us inquiry. Saves data + notifies admin. |
| `GET`  | `/v1/contact-us?mail_status=&limit=` | List contact-us inquiries (internal/ops). |
| `GET`  | `/v1/contact-us/{id}` | Fetch a single contact-us inquiry. |
| `GET`  | `/health` | Liveness/readiness probe. |

### POST /v1/contact-us — request body

```json
{
  "inquiry_type": "sales",
  "full_name": "Jordan Mensah",
  "work_email": "jordan@operator.com",
  "country": "GB",
  "message": "Interested in the ZoikoNex BSS platform for our MVNO launch.",
  "consent": true,
  "source_page": "/contact-us"
}
```

Required: `inquiry_type`, `full_name`, `work_email`, `country`, `message`, `consent` (must be `true`).
`inquiry_type` must be one of: `sales`, `support`, `partnership`, `developers`,
`security`, `press`.

### POST /v1/contact-us — response (201)

```json
{
  "contact_us_id": "b3f1c2d4-...",
  "inquiry_type": "sales",
  "full_name": "Jordan Mensah",
  "work_email": "jordan@operator.com",
  "country": "GB",
  "consent": true,
  "mail_status": "SENT",
  "mailed_at": "2026-07-18T10:15:03Z",
  "created_at": "2026-07-18T10:15:02Z"
}
```

When the admin notification fails, the same 201 is returned with
`"mail_status": "NOT_SENT"` and a `"mail_error"` explaining why. The submission
is stored in `request_forms.contact_us` regardless.

### POST /v1/demo-requests — request body

```json
{
  "full_name": "Jordan Mensah",
  "work_email": "jordan@operator.com",
  "organization": "Acme MVNO",
  "job_title": "CTO",
  "country": "United Kingdom",
  "operator_type": "mvno",
  "project_requirements": "Migrating a 500k-subscriber base off a legacy BSS.",
  "source_page": "/request-a-demo"
}
```

Required: `full_name`, `work_email`, `organization`, `country`, `operator_type`.
`operator_type` must be one of: `tier-1-mno`, `tier-2-mno`, `mvne`, `mvna`,
`mvno`, `enterprise-iot`, `strategic-partner`, `other`.

### POST /v1/demo-requests — response (201)

```json
{
  "demo_request_id": "b3f1c2d4-...",
  "full_name": "Jordan Mensah",
  "work_email": "jordan@operator.com",
  "organization": "Acme MVNO",
  "job_title": "CTO",
  "country": "United Kingdom",
  "operator_type": "mvno",
  "mail_status": "SENT",
  "mailed_at": "2026-07-07T10:15:03Z",
  "created_at": "2026-07-07T10:15:02Z"
}
```

When the admin notification fails, the same 201 is returned with:

```json
{
  "mail_status": "NOT_SENT",
  "mail_error": "SMTP is not configured (SMTP_HOST is empty)"
}
```

---

## 4. Error Handling

| HTTP | `code` | Meaning |
|---|---|---|
| 400 | `INVALID_INPUT` | Body is not valid JSON. |
| 422 | `VALIDATION_ERROR` | A required field is missing or `operator_type` is invalid. `message` states which. |
| 404 | `NOT_FOUND` | No submission with that id (GET by id). |
| 500 | `INTERNAL_ERROR` | Unexpected server-side failure. |

Note: a failed **e-mail** is *not* an error response — the submission still
returns `201`. Inspect `mail_status` / `mail_error` in the body to know whether
the admin was notified.

Error envelope:

```json
{ "code": "VALIDATION_ERROR", "message": "work email is not a valid address" }
```
