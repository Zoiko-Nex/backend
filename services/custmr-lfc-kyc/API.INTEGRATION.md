# custmr-lfc-kyc — Frontend & API Integration Guide

Identity verification (KYC) and Customer Lifecycle management. Tracks verification states and provides an immutable audit trail.

## 1. Connection Info

| | Value |
|---|---|
| REST Base URL (dev) | `http://localhost:8091` |
| gRPC (dev) | `localhost:50061` |
| Health Check | `GET /health` |
| Swagger UI | `GET /swagger` |

## 2. Auth & Headers

- **Header**: `Authorization: Bearer <JWT>`
- **Tenant/Brand**: extracted automatically from the JWT.
- **Roles**: High-privilege actions (like REJECT) require `scope_kyc_write`.

### Required Scopes:
- `scope_kyc_read`: View cases, docs, and lifecycle logs.
- `scope_kyc_write`: Transitions and manual reviews.

## 3. Error Handling

Standard ZoikoNex error contract (ZN-ADR-004):
| Code | HTTP | Meaning |
|---|---|---|
| `NOT_FOUND` | 404 | Case or subscriber ID does not exist |
| `INVALID_TRANSITION` | 422 | E.g. trying to APPROVE a DRAFT case directly |
| `UNAUTHORIZED` | 401/403 | Missing token or required scope |

## 4. Endpoint Matrix

| Method | Path | Scope | Notes |
|---|---|---|---|
| `POST` | `/v1/kyc/cases` | `kyc_write` | Creates a new DRAFT case |
| `GET` | `/v1/kyc/cases/{id}` | `kyc_read` | Fetch full case details |
| `PATCH` | `/v1/kyc/cases/{id}` | `kyc_write` | Apply transition (SUBMIT, APPROVE, etc.) |
| `POST` | `/v1/kyc/documents` | `kyc_write` | Register storage ref for ID docs |
| `GET` | `/v1/kyc/customers/{id}/lifecycle` | `kyc_read` | Fetch immutable audit trail |

## 5. Integration Code Examples

### Apply State Transition (JavaScript)
```javascript
const approve = await fetch("http://localhost:8091/v1/kyc/cases/case-123", {
  method: "PATCH",
  headers: {
    "Authorization": `Bearer ${token}`,
    "Content-Type": "application/json"
  },
  body: JSON.stringify({
    action: "APPROVE",
    reviewed_by: "agent-id-456",
    risk_score: 5,
    risk_level: "LOW"
  })
});
```

### Upload Document Metadata (Shell)
```bash
curl -X POST http://localhost:8091/v1/kyc/documents \
  -H "Authorization: Bearer $TOKEN" \
  -d '{
    "case_id": "c123",
    "document_type": "PASSPORT",
    "storage_ref": "s3://zoiko-kyc/passports/my-pic.jpg"
  }'
```

## 6. Lifecycle Events (Kafka)
- `kyc.status.changed.v1`: Vital for downstream systems (Billing, Fraud) to react.
- `kyc.verification.completed.v1`: Final signal for service activation.
