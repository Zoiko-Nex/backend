# Transatel adapter — Zoiko Mobile UK (EE via Transatel)

Issue: Zoiko-Nex/backend#72 · Handoff: ZN-INT-MVNO-001 v2.0 §5C · Engineering spec: ZN-INT-TSL-001 · Route tier: T1

## Source of truth

Transatel publishes an OpenAPI spec for each API at developers.transatel.com
(Download button on each API reference page). This adapter follows the
**connectivity-management subscribers spec, version 1.43**, retrieved
2026-12-16, served at `https://api.transatel.com/connectivity-management/subscribers/docs/api-docs`,
and, for eSIM, the **SIM management sims spec, version 1.17**
(`https://api.transatel.com/sim-management/sims/docs/api-docs`).
Errors follow RFC 7807 (developers.transatel.com/docs/errors).

The public spec settles paths, shapes, statuses and error format. It does not
say what our UK account may call, or give the login and test SIMs:
those come from the Transatel account (open questions below).

The old WooCommerce plugin (`transatel-api-manager` v2.0.5) is superseded by the
public spec and is not a source for this adapter.

## Status

| Area | State |
|---|---|
| `provisioning.subscriber.get` | Implemented: by SIM serial, or by MSISDN when no SIM serial is given |
| `provisioning.sim.activate`, `provisioning.subscriber.suspend`, `provisioning.subscriber.restore` (Transatel "reactivate"), `provisioning.subscriber.terminate` | Translation implemented (Build/Parse). **Not callable**: the canonical gateway refuses every provisioning write (`providergateway.dispatch`) |
| Transaction status, SIM swap, MSISDN swap, modify | In the catalogue, invoked directly (no canonical operation). In UAT the new SIM or number in a swap must also be a test subscriber |
| Catalogue and seeding | `catalog.go`: 10 operations; `POST /v1/connectors/{id}/operations/seed` registers them all UNCERTIFIED |
| Response classification | `interpreter.go`: a write's 201 is PENDING (never SUCCESS), its `transactionId` is recorded; RFC 7807 titles classified; 501 is a refusal, a 5xx on a write OUTCOME_UNKNOWN; writes never retried. A catalogue row is trusted only when name, method and path all match |
| Test SIMs (UAT) | The SIM serial or number in the path is checked against the registered test subscribers (`PathSubscribers`), like a body field |
| UK porting (PAC / STAC) | In the catalogue, invoked directly. Port-in and switch-in events complete their request (DONE as SUCCESS; CANCELED, INVALIDATED, ATTACH/FAILED as refused). The number being ported in must be a test number in UAT. Use for customers waits on UK Operations sign-off (question 6). Cancelling a PAC / STAC is left out: the code would be in the URL |
| eSIM profile | In the catalogue: state read and release. The release answers with the activation code and QR, returned once and never stored |
| Inbound events | Built (#178): `POST /v1/callbacks/transatel/{endpoint_id}/{token}`, signature `X-TSL-Signature-256` required, `204` on receipt. Completing events (ACTIVATED, SUSPENDED, REACTIVATED, TERMINATED, MODIFIED, swaps) complete the invocation with the same `transactionId`. See `callback.go` and RUNBOOK §9.4 |
| Authentication | Not in the adapter by design. The account's API client ID and secret are the "username" and "password" Transatel issued; Transatel compares them exactly as typed (RUNBOOK 9.7). Check a login with `scripts/transatel-login-check.sh`. OAuth2 client credentials at `https://api.transatel.com/authentication/api/token`, handled by the invocation gateway (`repository/oauth2cc`). Same host as the API, as the gateway requires. Token issued for our account on 2026-12-17 |
| Fixtures | `testdata/spec/` holds the spec's published examples; no capture from our account yet. See `testdata/README.md` |

## Endpoints used

Base: `https://api.transatel.com`. The list is `catalog.go`; this table is
checked against it by `docs_test.go`.

| Operation name (capability matrix) | Method and path | Canonical operation |
|---|---|---|
| `transatel_subscriber_get_by_iccid` | `GET /connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}` | `provisioning.subscriber.get` |
| `transatel_subscriber_get_by_msisdn` | `GET /connectivity-management/subscribers/api/subscribers/msisdn/{msisdn}` | `provisioning.subscriber.get` |
| `transatel_transaction_get` | `GET /connectivity-management/subscribers/api/transactions/{transactionId}` | (direct invoke) |
| `transatel_sim_activate_by_iccid` | `POST /connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/activate` | `provisioning.sim.activate` |
| `transatel_subscriber_suspend_by_iccid` | `POST /connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/suspend` | `provisioning.subscriber.suspend` |
| `transatel_subscriber_reactivate_by_iccid` | `POST /connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/reactivate` | `provisioning.subscriber.restore` |
| `transatel_subscriber_terminate_by_iccid` | `POST /connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/terminate` | `provisioning.subscriber.terminate` |
| `transatel_subscriber_sim_swap_by_iccid` | `POST /connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/sim-swap` | (direct invoke) |
| `transatel_subscriber_msisdn_swap_by_iccid` | `POST /connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/msisdn-swap` | (direct invoke) |
| `transatel_subscriber_modify_by_iccid` | `POST /connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/modify` | (direct invoke) |
| `transatel_uk_portability_get` | `GET /connectivity-management/subscribers/api/portability/uk` | (direct invoke) |
| `transatel_uk_port_in_request_by_iccid` | `POST /connectivity-management/subscribers/api/portability/uk/sim-serial/{iccid}/request` | (direct invoke) |
| `transatel_uk_port_date_change_by_iccid` | `POST /connectivity-management/subscribers/api/portability/uk/sim-serial/{iccid}/portability-date/update` | (direct invoke) |
| `transatel_uk_port_cancel_by_iccid` | `POST /connectivity-management/subscribers/api/portability/uk/sim-serial/{iccid}/cancel` | (direct invoke) |
| `transatel_uk_switch_code_request_by_iccid` | `POST /connectivity-management/subscribers/api/portability/uk/sim-serial/{iccid}/{codeType}/request` | (direct invoke) |
| `transatel_esim_get_by_iccid` | `GET /sim-management/sims/api/esims/sim-serial/{iccid}` | (direct invoke) |
| `transatel_esim_release_by_iccid` | `PATCH /sim-management/sims/api/esims/sim-serial/{iccid}` | (direct invoke) |
| `transatel_webhook_list` | `GET /webhooks/api/webhooks` | (direct invoke) |
| `transatel_webhook_create` | `POST /webhooks/api/webhooks` | (direct invoke) |
| `transatel_webhook_update` | `PUT /webhooks/api/webhooks/{webhookId}` | (direct invoke) |
| `transatel_webhook_send_test_event` | `POST /webhooks/api/webhooks/{webhookId}` | (direct invoke) |

## Activation

Request: the spec's `ActivateRequestWithServiceProfile` variant. The UK
account `MVNA_UK_EEL_ZOIKOTELECOM` has seven service profiles on one wholesale
rate plan, MVNA Wholesale PAYM 7 (Service Profile & Rate Plan Register,
2026-12-16). Per the founder (2026-12-16), every SIM is **activated on
"Commercial Zoiko"**, and the other six profiles (Zoiko 1GB, 3GB, 10GB, 30GB,
100GB, Unlimited) carry the data bundles. So a new line is two steps:

1. Activate on the activation profile (below).
2. Once the activation is confirmed (ACTIVATED event), apply the customer's
   bundle with `transatel_subscriber_modify_by_iccid`, body
   `{"serviceProfile": "<bundle>"}`.

A lookup maps the line's current profile back to a product, so it shows the
bundle once step 2 is done.

| Field | Sent | Source |
|---|---|---|
| `serviceProfile` (required in this variant) | yes | the connector's BILLING_CODE setting `transatel.activation_profile` ("Commercial Zoiko"); missing is refused. The product must still have a PLAN mapping to its bundle profile, or the activation is refused, so no line goes live without a bundle to apply |
| `ratePlan` | when set | the connector's BILLING_CODE setting `transatel.rate_plan` (the account's wholesale rate plan); left out when not registered |
| `externalReference` | yes | the idempotency key, so an OUTCOME_UNKNOWN can be traced. The spec promises no deduplication on it |
| `subscriberCountryOfResidence` | no | optional; ISO 3166-1 alpha-2 (`GB`, not `UK`). Not on the canonical request |
| `options`, `group`, `isCorporate`, `metadata` | no | no canonical concept yet |

Answer: 201 `{simSerial, transactionId, transactionStatus}` where
`transactionStatus` is `PENDING` or `SUCCESS`. Both describe only the
synchronous step, so the result is always `PENDING`, unconfirmed. The line is
live once the ACTIVATED event arrives (it completes the invocation) or
`transatel_transaction_get` shows `asyncStatus` `DONE`.

## Suspend, reactivate, terminate

Addressed by SIM serial only; a request carrying only a number is refused, so
the caller looks the SIM up first and acts on the line it checked. The body is
`{}`: the spec's optional `ratePlan` would change the plan and `metadata`
persists on the subscriber, so neither is sent. The canonical `reason` and the
idempotency key are kept in ZoikoNex's own record (Transatel has no field for
the reason). Each answers 201 like activation and is read as `PENDING`,
unconfirmed, until a read or event confirms it.

**Terminate cannot be undone** (spec: "This operation cannot be reverted").
Whether Transatel holds the number afterwards is not in the public spec.

## Line statuses

The spec's fixed list, translated in `adapter.go` (`lineStates`). No STATUS
mapping is needed per connector.

| Transatel | Canonical |
|---|---|
| `Active` | ACTIVE |
| `Suspended`, `Operator_Barred`, `Tariff_Holiday` | SUSPENDED |
| `Terminated` | DEACTIVATED |
| `Available`, `Loaded`, `Pre-Activated`, `TestMode` | UNKNOWN (not yet in service; no canonical state describes them) |

Any other value, or a different spelling, reads UNKNOWN.

## Errors

The code is the RFC 7807 `title`, the message is `detail`.

| Answer | Read as | Write as |
|---|---|---|
| title `SUBSCRIBER_NOT_FOUND` (any status) | RESOURCE_NOT_FOUND | RESOURCE_NOT_FOUND |
| 401 | AUTHENTICATION_FAILED | AUTHENTICATION_FAILED |
| 403 (`INSUFFICIENT_PERMISSION`: account not entitled) | AUTHENTICATION_FAILED | AUTHENTICATION_FAILED |
| 404, 405, 406, 415 (the URL or method maps to no operation) | UNMAPPED_PROVIDER_ERROR | UNMAPPED_PROVIDER_ERROR |
| 429 | RATE_LIMITED | RATE_LIMITED |
| 501 (not available to the account) | UNSUPPORTED_OPERATION | UNSUPPORTED_OPERATION |
| 400, 409, 422 | UNMAPPED_PROVIDER_ERROR | DECLINED |
| 5xx, a timeout, reset or cut-off answer after sending, other | PROVIDER_UNAVAILABLE | **OUTCOME_UNKNOWN**: query before retrying |
| Connection refused (nothing sent) | PROVIDER_UNAVAILABLE | PROVIDER_UNAVAILABLE |

A 404 is never read as a missing line: Transatel's gateway answers 404
`NOT_FOUND` when the URL maps to no operation.

## Open questions (Transatel account and Zoiko)

1. Which APIs is the UK account permitted to use (otherwise 403 `INSUFFICIENT_PERMISSION`)?
2. Which Zoiko Mobile UK product uses which service profile (and what "Commercial Zoiko" is for); whether the API values match the display names in the register exactly; any required `group` or `options`.
3. eSIM: one-time delivery of the activation code / QR, resend and swap rules (#177).
4. Does Transatel deduplicate on `externalReference`? Rate limits and quota?
5. Events: retry duration and ordering guarantees (signing is public and built).
6. UK porting: dates, notifications and PAC / STAC rules, signed off by UK Operations (#177).
7. SIM swap authentication rules (a Zoiko decision).
8. Usage, roaming and spending caps: which feed is authoritative.

Also needed to test at all: client ID and secret for our account, and test SIMs.

## Certification pack (M01–M09, X01–X09)

What blocks each test is computed, not kept here: `readiness.go`, served at
`GET /v1/connectors/{id}/certification-readiness` for a Transatel connector. It
reads the adapter's operations, captured fixtures and the connector's
credentials, test subscribers and PLAN mappings. No test can be reported
passed; that needs a run against Transatel with evidence recorded.
