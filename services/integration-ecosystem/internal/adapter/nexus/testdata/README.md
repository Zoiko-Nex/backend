# Nexus adapter fixtures — EMPTY BY DESIGN

This directory holds no fixtures yet, and that is the honest state rather than an
oversight.

INT-LCM-004 gate G1 requires contract tests against version-controlled fixtures.
The rule the Stripe corpus states applies here identically:

> A fixture is a record of what the provider actually sends.

**Nexus has been observed answering exactly once.** On 27 Aug 2026
`POST /subscriber/information` returned `105 — subscriber is not valid` against a
placeholder MSISDN. What was recorded was the *meaning* of that answer, not its
JSON — no field names, no envelope shape, no nesting.

Writing fixtures from that would mean inventing response bodies and then testing
the adapter against my own invention. The tests would pass, the corpus would look
complete, and the first real call would fail on a field name nobody had ever
seen. That is the same failure mode as a reconciliation run that reports a match
it never computed, and it is worse here because it would be wearing the costume
of a passing test suite.

So: `nexus_contract_test.go` **skips with a stated reason** while this directory
is empty. It does not pass. A green suite must not be readable as "the contract is
verified".

---

## What has to be captured

From `zoikonex-prod` (`136.114.16.250` — nothing else is whitelisted), using a
**rotated** credential (the tested ones were shared in plaintext and are
compromised, see ZN-INT-IDD-001 §4).

Capture the raw response body byte-for-byte, plus the HTTP status. Do not
pretty-print, reorder or "tidy" it — the adapter reads what arrives.

### Priority 1 — closes the classification gap that blocks G1

| File | How to obtain | Why it is first |
|---|---|---|
| `result_codes_all.json` | `GET /result_code/all_result_code_examples` | The provider's full taxonomy. This single response is what turns most `UNMAPPED` answers into real classifications once its codes are added to `reference-data/nexus/result-codes.json`. Nothing else in this table is worth capturing before it. |

### Priority 2 — a success and a failure of the same read

| File | How to obtain | Expected canonical outcome |
|---|---|---|
| `subscriber_information_success.json` | `POST /subscriber/information` with a **real test MSISDN** | `SubscriberGetResponse`, state mapped, no provider vocabulary in the canonical response |
| `subscriber_information_105.json` | the same call with a placeholder MSISDN | `DECLINED`, non-retryable, `ProviderCode: "105"` |
| `device_info_success.json` | `POST /device/device_info` with a real IMEI | `DeviceInfo` with tri-state capabilities |
| `device_info_unknown_imei.json` | the same with a nonsense IMEI | whatever code Nexus returns — capture it, then classify it |

### Priority 3 — the shape questions the adapter currently guesses

| File | Answers |
|---|---|
| `login_success.json` | which field carries the token. `extractToken` accepts six names because this was never pinned (§3). Capture it and the function collapses to one. |
| `subscriber_information_success.json` | whether business fields sit at the top level or under `data`. `mergedFields` handles both because it is not known which. |
| any 2xx success response | **whether a success carries a result code at all.** The one assumption in the whole classifier is that a 2xx with no code means success. This confirms or kills it. |

### Priority 4 — writes, and only in sandbox

Do not capture these against a production subscriber. Every one has an effect and
several cannot be undone by a second call.

| File | Operation |
|---|---|
| `sim_activate_success.json` | `PUT /subscriber/sim` |
| `sim_activate_duplicate.json` | the same call with the same `partnerTransactionId` — **this is the one that answers whether Nexus deduplicates or merely echoes**, which decides the retryability of all 32 mutating operations |
| `suspend_success.json` | `PUT /subscriber/suspend` |
| `suspend_already_suspended.json` | suspending a suspended subscriber |

---

## Rules for anything added here

1. **Never edit a fixture to make a test pass.** If Nexus changed, bump
   `apiVersion` in `adapter.go`, capture a new fixture, and reason about the
   mapping.
2. **No real identifiers, tokens, PII or activation material.** MSISDNs and
   ICCIDs are personal data (§10); replace them with values from a documented
   synthetic range and keep them consistent with the test assertions. An eSIM QR,
   activation code, matching ID or confirmation code is `HIGHLY_RESTRICTED`
   (INT-TEL-009) and must never be committed in any form.
3. **A bearer token must never appear in a fixture.** Redact the whole value; its
   presence or absence is not what these tests check.
4. **Capture failures too.** A corpus of only successes proves the adapter works
   when nothing goes wrong, which is not the interesting half.

## Once this directory is populated

Remove the skip in `nexus_contract_test.go`, list each file in the manifest there,
and G1 becomes assessable. Until then the gate is `⛔`, and
`GET /v1/connectors/{id}/certification-readiness` reports it as such from code
rather than from anyone's recollection.
