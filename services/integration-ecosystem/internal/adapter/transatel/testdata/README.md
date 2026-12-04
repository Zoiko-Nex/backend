# Transatel adapter fixtures — EMPTY BY DESIGN

No Transatel UK response has been captured, so there are no fixtures. The rule the
Stripe and Nexus corpora follow applies: **a fixture is a record of what the
provider actually sent.** Inventing bodies and testing the adapter against them
would produce a green suite that verifies nothing.

`adapter_test.go` uses clearly labelled synthetic bodies to test the adapter's
*safety rules* (never guess ACTIVE, never pass an unmapped plan through, classify
every HTTP status). It is not a contract test.

## To capture (sandbox, synthetic subscribers only — never production data)

| Fixture | Call | Purpose |
|---|---|---|
| `subscriber_get_active.json` | lookup by ICCID, live test line | real field names for iccid/msisdn/status/plan |
| `subscriber_get_suspended.json` | lookup, barred test line | status vocabulary |
| `subscriber_get_by_msisdn.json` | lookup by MSISDN | confirms MSISDN addressing exists |
| `error_not_found.json` | unknown ICCID | 404 body shape |
| `error_unauthorized.json` | expired token | 401 body shape |
| `error_rate_limited.json` | if reproducible | 429 body + Retry-After |

Mask MSISDN/ICCID to synthetic values before committing (INT-DPR-006).

After capture: narrow the `keys*` candidate lists in `adapter.go` to the one
confirmed key each, and register the STATUS and PLAN mappings for the connector.
