# Transatel adapter — Zoiko Mobile UK (EE via Transatel)

Issue: Zoiko-Nex/backend#72 · Handoff: ZN-INT-MVNO-001 v2.0 §5C · Engineering spec: ZN-INT-TSL-001 · Route tier: T1

## Source of truth

Transatel publishes an OpenAPI spec for each API at developers.transatel.com
(Download button on each API reference page). This adapter follows the
**connectivity-management subscribers spec, version 1.43**, retrieved
2026-12-16, served at `https://api.transatel.com/connectivity-management/subscribers/docs/api-docs`.
Errors follow RFC 7807 (developers.transatel.com/docs/errors).

The public spec settles paths, shapes, statuses and error format. It does not
say what our UK account may call, which rate plans it has, or give test SIMs:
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
| UK porting (PAC / STAC), eSIM profile | In the spec, not built yet: #177 |
| Inbound events | Built (#178): `POST /v1/callbacks/transatel/{endpoint_id}/{token}`, signature `X-TSL-Signature-256` required, `204` on receipt. Completing events (ACTIVATED, SUSPENDED, REACTIVATED, TERMINATED, MODIFIED, swaps) complete the invocation with the same `transactionId`. See `callback.go` and RUNBOOK §9.4 |
| Authentication | Not in the adapter by design. OAuth2 client credentials at `https://api.transatel.com/authentication/api/token`, handled by the invocation gateway (`repository/oauth2cc`). Same host as the API, as the gateway requires. Not yet exercised: no credentials |
| Fixtures | `testdata/spec/` holds the spec's published examples; no capture from our account yet. See `testdata/README.md` |

## Endpoints used

Base: `https://api.transatel.com/connectivity-management/subscribers`

| Operation name (capability matrix) | Method and path | Canonical operation |
|---|---|---|
| `transatel_subscriber_get_by_iccid` | `GET /api/subscribers/sim-serial/{iccid}` | `provisioning.subscriber.get` |
| `transatel_subscriber_get_by_msisdn` | `GET /api/subscribers/msisdn/{msisdn}` | `provisioning.subscriber.get` |
| `transatel_sim_activate_by_iccid` | `POST /api/subscribers/sim-serial/{iccid}/activate` | `provisioning.sim.activate` |
| `transatel_subscriber_suspend_by_iccid` | `POST /api/subscribers/sim-serial/{iccid}/suspend` | `provisioning.subscriber.suspend` |
| `transatel_subscriber_reactivate_by_iccid` | `POST /api/subscribers/sim-serial/{iccid}/reactivate` | `provisioning.subscriber.restore` |
| `transatel_subscriber_terminate_by_iccid` | `POST /api/subscribers/sim-serial/{iccid}/terminate` | `provisioning.subscriber.terminate` |

## Activation

Request: the spec's `ActivateRequestWithOptions` variant.

| Field | Sent | Source |
|---|---|---|
| `ratePlan` (required in this variant) | yes | the connector's PLAN mapping for the canonical product; unmapped is refused, never defaulted |
| `externalReference` | yes | the idempotency key, so an OUTCOME_UNKNOWN can be traced. The spec promises no deduplication on it |
| `serviceProfile` | no | the other variant; used only if the account sells by service profile (question 2) |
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
| 5xx, timeout, other | PROVIDER_UNAVAILABLE | **OUTCOME_UNKNOWN**: query before retrying |

A 404 is never read as a missing line: Transatel's gateway answers 404
`NOT_FOUND` when the URL maps to no operation.

## Open questions (Transatel account and Zoiko)

1. Which APIs is the UK account permitted to use (otherwise 403 `INSUFFICIENT_PERMISSION`)?
2. Rate plan (or service profile) for each Zoiko Mobile UK product; any required `group` or `options`.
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
