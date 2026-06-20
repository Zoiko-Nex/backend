# ai-decision-intelligence — Frontend & API Integration Guide

Governed Prediction & Recommendation Engine (Domain 16). This service provides scoring, anomaly detection, and commercial recommendations for the ZoikoNex ecosystem.

## 1. Connection Info

| | Value |
|---|---|
| REST Base URL (dev) | `http://localhost:8096` |
| gRPC (dev) | `localhost:50066` |
| Health Check | `GET /health` |
| Swagger UI | `GET /swagger` |

## 2. Auth & Headers

Authenticated routes require a RS256 JWT issued by `identity-tenancy`.
- **Header**: `Authorization: Bearer <JWT>`
- **Tenant Isolation**: `tenant_id` and `brand_id` are extracted from the JWT.
- **AI Guardrail**: This service **never** modifies Class A data. It only produces recommendations.

### Required Scopes:
- `scope_ai_read`: View existing scores and recommendations.
- `scope_ai_recommend`: Trigger a re-scoring or request a new prediction.

## 3. Metadata Standard (CTO Mandatory)

Every prediction or recommendation response **MUST** include the following metadata object:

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

## 4. Endpoint Matrix

| Method | Path | Scope | Notes |
|---|---|---|---|
| `POST` | `/v1/ai/scores/fraud` | `ai_recommend` | Real-time fraud scoring for a subscriber. |
| `POST` | `/v1/ai/recommendations/churn` | `ai_recommend` | Churn prediction and retention offer. |
| `GET` | `/v1/ai/recommendations/{id}` | `ai_read` | Fetch recommendation details and trace. |
| `GET` | `/v1/ai/models` | `ai_read` | List active models and deployment info. |

## 5. Integration Example (JavaScript)

```javascript
const response = await fetch("http://localhost:8096/v1/ai/scores/fraud", {
  method: "POST",
  headers: {
    "Authorization": `Bearer ${token}`,
    "Content-Type": "application/json"
  },
  body: JSON.stringify({
    subscriber_id: "sub_9901",
    lookback_days: 30
  })
});
const data = await response.json();
console.log(`Risk Score: ${data.score} (${data.ai_metadata.explanation})`);
```

## 6. Events (Kafka)
- `ai.recommendation.created.v1`: Emitted when a new recommendation is drafted.
- `ai.anomaly.detected.v1`: Vital for Fraud and Revenue Assurance domains.
