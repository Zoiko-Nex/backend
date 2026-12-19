# Nexus adapter fixtures

Answers Nexus actually sent, used by `contract_test.go` (certification gate G1).

## Captured

| File | Call | Captured |
|---|---|---|
| `result_codes_all.json` | `GET /result_code/all_result_code_examples` | 2026-12-16 |
| `subscriber_information_success.json` | `POST /subscriber/information` on a registered test line | 2026-12-16 |
| `subscriber_usage_success.json` | `POST /subscriber/usage` on the DriverX test line; identifiers replaced with placeholders, plus one added bucket with a scope and unit Nexus has not sent (`TEST_UNKNOWN`) | 2026-12-18 |
| `subscriber_usage_106.json` | `POST /subscriber/usage` with only `msisdn` on the DriverX test line: HTTP 400, code 106 "The Sim was not found in the system." | 2026-12-19 |
| `subscriber_usage_106.json` (not captured yet) | `POST /subscriber/usage` with only `msisdn`: Nexus answers code 106 (seen live 2026-12-15, body not kept). Capture through `POST /v1/connectors/{id}/invoke` on a test line | – |

How they were captured: through the platform gateway (`POST /v1/connectors/{id}/invoke`)
from the whitelisted server, which returns the provider body as received. The
console proxy decodes it once, which keeps key order and strings; the captures
were checked for unquoted numbers longer than 15 digits (none). Whitespace is
not significant and was compacted.

Replaced values (documented synthetic range, keep consistent with tests):

| Field | Value |
|---|---|
| `msisdn` | `2025550142` (555-01xx is reserved for fiction) |
| `iccid` | `8901260000000000042` |
| `imsi` | `310260000000042` |
| `customerId` | `10000042` |
| `billingCode` | `00000042` |
| `e911Address` | `100 TEST ST, ANYTOWN, CA 90000-0000` |

Everything else, including dates, plan ID and product list, is as Nexus sent it.

## Not captured, and why

| File | Why not yet |
|---|---|
| `subscriber_information_105.json` | A read of a non-test number is refused before Nexus while the connector is in UAT. Capture after go-live. |
| `device_info_success.json`, `device_info_unknown_imei.json` | Device lookup is blocked before go-live on purpose. |
| `sim_activate_*.json`, `suspend_*.json` | Writes change a live line. Nexus has no sandbox. The duplicate question is answered: Nexus does not deduplicate. |

## Rules for anything added here

1. **Never edit a fixture to make a test pass.** If Nexus changed, capture a new
   fixture and reason about the mapping.
2. **No real identifiers, tokens or activation material.** Replace MSISDNs, ICCIDs,
   IMSIs, IMEIs, customer IDs and addresses with values from the range above. An
   eSIM QR, activation code, matching ID or confirmation code must never be
   committed in any form.
3. **Capture failures too.** A corpus of only successes proves nothing about the
   interesting half.
4. Name every new file in the corpus manifest in `contract_test.go`.
