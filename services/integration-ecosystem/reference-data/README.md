# Provider reference data

Data the platform needs from a provider's own documents, kept in the repo so it
is versioned and reviewed, and imported through the API so it can change without
a deploy. Nothing here is compiled into the service.

## `nexus/result-codes.json`

What each MVNOC Nexus / T-Mobile result code means. The gateway classifies every
Nexus answer against a connector's imported copy (ZN-INT-IDD-001 §8). Nexus
answers refusals with HTTP 200, so a connector without these codes classifies
every answer as `UNMAPPED`.

**Sources** (received from MVNOC on 2026-10-21):
- MVNOC/T-Mobile GENS error code table → the `CARRIER` rows (`GENS-xxxx`)
- MVNOC Nexus Async Document v1.6 → `100` and the `PORT` rows. Port reasons
  (`8A-…`, `6P-…`, `MPE…`) arrive in the message of `GENS-0047`, so they are stored
  as message-specific rows of that code.
- Observed in testing (2026-08-27) → `105`

**Classification policy.** Each row carries the platform's decision
(`outcome_class`) next to the provider's own fields, which are kept verbatim:

| Provider says | `outcome_class` |
|---|---|
| Warning | `SUCCESS` (severity `WARNING`) |
| Request content wrong or not allowed | `BUSINESS_REJECTION` |
| Subscriber / SIM / IMEI not found | `NOT_FOUND` |
| Another transaction for it is in flight | `IN_PROGRESS_CONFLICT` |
| Quota ("high volume") | `RATE_LIMITED` |
| Outage, timeout, temporary failure | `TRANSIENT` |
| Internal fault, call the help desk | `PROVIDER_FAULT` with `requires_escalation` |

T-Mobile's "Retriable: Yes" means *correct the request and resubmit*, not *safe
to repeat*. It is stored as `provider_resubmittable` and never drives automatic
retry.

**Changing it.** Edit the JSON, then run
`go test ./internal/adapter/nexus/ -run Reference`: it applies the import's own
validation and checks the classification of real response shapes.
`INTEGRATION_TEST_DSN=… go test ./internal/repository/postgres/ -run Reference`
also imports it into a real database.

**Importing it** into a connector (scope `integration:mapping:write`):

```bash
curl -X POST "$BASE/v1/connectors/$CONNECTOR_ID/result-codes/import" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  --data @reference-data/nexus/result-codes.json
```

Re-importing is safe: unchanged rows are left untouched, and the response says
how many rows were created, updated and unchanged.

## `nexus/rate-policies.json`

MVNOC's limits (answer #4, 2026-10-21) as rate policies: bulk operations at most
4 per second across the connector, and state-changing calls at most 20 per hour
and 5 s apart per subscriber. Interpretations are recorded in each policy's
`source_reference`. Apply with `PUT /v1/connectors/{id}/rate-policies` (the file
is the request body); `go test ./internal/adapter/nexus/ -run Reference` checks
it names only effect classes the catalogue has.

**Still missing:** Nexus's own result codes beyond `100` and `105`. They come
from `GET /result_code/all_result_code_examples`, which needs a live credential.
Add them here once captured.
