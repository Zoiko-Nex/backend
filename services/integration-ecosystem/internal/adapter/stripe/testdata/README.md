# Stripe adapter fixtures

ED-2026-08 §6.1 requires "contract tests against version-controlled fixtures and,
where available, provider sandbox schemas." These files are the version-controlled
half: real Stripe response shapes, captured field-for-field, committed so the
adapter's mapping is pinned rather than re-derived from memory.

Rules for changing anything in here:

- A fixture is a record of what the provider actually sends. Do not edit one to
  make a test pass — if Stripe changed, bump `apiVersion` in `stripe.go`, capture
  a new fixture, and reason about the mapping.
- Amounts are in minor units and must stay consistent with the assertions in
  `stripe_contract_test.go`, which prove the economic amount survives the round
  trip unchanged (§4.5, §6.1).
- No real identifiers, tokens or PII. The `pi_`/`pm_` values here are synthetic.

| File | Represents | Expected canonical outcome |
|---|---|---|
| `authorize_requires_capture.json` | auth-only succeeded | `AUTHORIZED` |
| `authorize_succeeded.json` | auth + capture succeeded | `CAPTURED` |
| `authorize_processing.json` | async, not yet decided | `PENDING` |
| `authorize_requires_action.json` | 3-D Secure needed | `REQUIRES_ACTION` + next action URL |
| `authorize_requires_payment_method.json` | issuer refused after confirm | `DECLINED` + canonical reason |
| `authorize_unknown_status.json` | a status this adapter does not know | `UNMAPPED_PROVIDER_ERROR`, never success |
| `error_card_declined.json` | HTTP 402 card_error | `DECLINED`, non-retryable |
| `error_insufficient_funds.json` | HTTP 402 with decline_code | `DECLINED` + canonical reason |
| `error_authentication.json` | HTTP 401 bad API key | `AUTHENTICATION_FAILED`, non-retryable |
| `error_rate_limited.json` | HTTP 429 | `RATE_LIMITED`, retryable |
| `error_api_error.json` | HTTP 500 provider fault | `PROVIDER_UNAVAILABLE`, retryable |
| `error_idempotency_reuse.json` | key reused with a different body | `DUPLICATE_REQUEST`, non-retryable |
| `error_invalid_request.json` | HTTP 400 bad parameter | `INVALID_REQUEST`, non-retryable |
| `error_html_gateway.html` | an edge proxy answered, not Stripe | classified from HTTP status, not guessed |
