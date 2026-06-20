# ai-decision-intelligence — Frontend & API Integration Guide

Governed Prediction & Recommendation Engine (Domain 16). This service provides scoring, anomaly detection, and commercial recommendations for the ZoikoNex ecosystem while strictly adhering to the **AI Guardrail** (No Class A mutation).

## 1. Connection Info

| Environment | Base URL | gRPC | Health |
|---|---|---|---|
| Development | `http://localhost:8096` | `localhost:50066` | `/health` |
| Staging | `http://ai.sta.zoikonex.internal` | `ai-grpc.sta.zoikonex.internal` | `/health` |

## 2. Auth & Headers (Mandatory)

Authenticated routes require a RS256 JWT issued by `identity-tenancy`.
- **Header**: `Authorization: Bearer <JWT>`
- **Tenant Isolation**: The `tenant_id` and `brand_id` are extracted directly from the JWT. Submission of these values in the header/body is ignored to prevent tenant spoofing.
- **Traceability**: All requests should include `X-Correlation-ID` for end-to-end tracing across the 18 domains.

### Required Scopes:
- `scope_ai_read`: View existing scores and recommendations.
- `scope_ai_recommend`: Trigger a re-scoring or request a new prediction.

## 3. Metadata Standard (CTO Mandatory Section 27.1)

Every prediction or recommendation response **MUST** include the following metadata object for defense-grade transparency:

```json
"ai_metadata": {
  "model_version_id": "churn-predictor-v2.1",
  "confidence_score": 0.89,
  "explanation": "Based on 3 missed payments and low data usage in the last 30 days.",
  "risk_category": "HIGH",
  "human_approval_required": true,
  "evidence_id": "ev_123456789"
}
```

## 4. Error Handling (ZN-ADR-004)

All errors return the standard ZoikoNex envelope:

| HTTP | Error Code | Description |
|---|---|---|
| 400 | `INVALID_INPUT` | The request body or parameters are malformed. |
| 401 | `UNAUTHORIZED` | Invalid or expired JWT token. |
| 403 | `INSUFFICIENT_SCOPE` | Token lacks `scope_ai_recommend`. |
| 422 | `BUSINESS_RULE_VIOLATION` | Requested action violates the AI Guardrail. |

## 5. Integration Sample (JavaScript / Next.js)

```javascript
/**
 * Fetches a fraud risk score for a subscriber
 * @param {string} token - Valid User JWT
 * @param {string} subscriberId - Target MSISDN or ID
 */
export async function getFraudScore(token, subscriberId) {
  const response = await fetch("http://localhost:8096/v1/ai/scores/fraud", {
    method: "POST",
    headers: {
      "Authorization": `Bearer ${token}`,
      "Content-Type": "application/json",
      "X-Correlation-ID": "corr-123-abc"
    },
    body: JSON.stringify({ subscriber_id: subscriberId })
  });

  if (!response.ok) {
    const error = await response.json();
    throw new Error(`AI_ERROR: ${error.message} (${error.error})`);
  }

  return response.json();
}
```

## 6. Events (Kafka)
- `ai.recommendation.created.v1`: Emitted when a new recommendation is drafted.
- `ai.anomaly.detected.v1`: Vital for cross-domain Revenue Assurance sync.
