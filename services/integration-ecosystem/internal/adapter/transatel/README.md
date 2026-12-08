# Transatel adapter — Zoiko Mobile UK (EE via Transatel)

Issue: Zoiko-Nex/backend#72 · Handoff: ZN-INT-MVNO-001 v2.0 §5C · Route tier: T1

## Status

| Area | State |
|---|---|
| `provisioning.subscriber.get` | Implemented; field names unverified |
| `provisioning.sim.activate` | Translation implemented (Build/Parse). **Not callable** — the canonical gateway refuses every provisioning write until idempotency, evidence and compensation are designed |
| Suspend, restore, swap, port | Not implemented — no evidence of their Transatel shape |
| eSIM profile lifecycle | Not started — needs new canonical operations (see below) |
| Authentication | Not in the adapter by design. `OAUTH2_CLIENT_CREDENTIALS` is handled by the invocation gateway (`repository/oauth2cc`); not yet exercised against Transatel's token endpoint |
| Contract fixtures | None — see `testdata/README.md` |

## Dependencies on other issues

- OAuth2 client-credentials auth — now in the gateway (RFC 6749). Transatel's
  token endpoint must be on the connector's `base_url` host and answer in RFC
  6749 form; unconfirmed until the UK pack or sandbox shows it.
- **#71** — two-tenant isolation test (gate before release).
- **#66** — *not* a blocker: routing is per tenant, and Zoiko Mobile UK has one
  provisioning connector.

## Activation — where the shape comes from

Not from the France "Light MVNO" guide. From Zoiko's own legacy WooCommerce
integration (`transatel-api-manager` v2.0.5), which activated live SIMs:

| | Legacy plugin | This adapter |
|---|---|---|
| Path | `POST /connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/activate` | operation `transatel_sim_activate_by_iccid`, path registered in the capability matrix |
| `ratePlan` | hard-coded `"MVNA Wholesale PAYM 7"` | resolved from the canonical product through the connector's PLAN mapping; unmapped → refused |
| `externalReference` | `WC-<order id>` | the idempotency key, so an OUTCOME_UNKNOWN can be reconciled |
| `subscriberCountryOfResidence` | defaulted to `FRA` / `UK` (wrong) | not sent — question 11 |
| `options[]` (bundle add-ons), `group` | per product / `"ZOIKO eSIM"` | not sent — no canonical concept yet |
| Answer | `transactionId` | `ProvisioningResult{State: PENDING, Confirmed: false, ProviderReference: transactionId}` |
| "…dedicated to activation…" error | fell back to `/modify` | `DECLINED` with the provider's detail; the caller decides |

Errors on a write: 401/403 auth, 429 throttled, 400/409/422 declined, 404 with a
body not-found, bare 404 unmapped, everything else (5xx, timeouts, unreadable
2xx) **OUTCOME_UNKNOWN** — query subscriber state before retrying.

The legacy plugin also called `/modify`, `PUT …/contact-info` and
`GET /sim-management/sims/api/esims/sim-serial/{iccid}`. None has a canonical
operation yet (contact info belongs with customer data; eSIM profile is below).

## Questions the UK MVNA interface pack must answer

ZN-INT-MVNO-001 §5C: the France "Light MVNO" guide is not a UK contract.

1. Which interfaces are enabled on the UK account: Authentication, Connectivity
   Management, SIM Management, Webhooks? Exact API version to pin.
2. Subscriber lookup: endpoint, addressing (ICCID and/or MSISDN), response fields.
3. Line status vocabulary and which states are final.
4. Error envelope: are business refusals non-2xx, or 2xx with an error body?
5. eSIM: profile states and events, one-time secure delivery of the activation
   code/QR, resend and swap rules.
6. Porting: PAC and STAC flows (port-in, protected port-out) — M05, M06.
7. SIM swap authentication — M07.
8. Spending caps, roaming and tariff mapping — M08.
9. Webhook authentication (signature/mTLS), retry and ordering guarantees — X04, X05.
10. Does the API accept an idempotency key on writes? Does it deduplicate on
    `externalReference`? Rate limits?
11. Activation: is `subscriberCountryOfResidence` required on the UK account,
    and in which code format? Which `group` and `options` apply per brand/product?
12. Is activation asynchronous (transaction id → event), and which event or
    status confirms it?

## eSIM profile lifecycle (to design)

§5C requires subscriber lifecycle and eSIM profile lifecycle to be separate.
Proposed canonical operations (contract change, ED-2026-08 change process):
`provisioning.esim_profile.get`, `.release`, `.resend`. Not added until the UK
pack confirms the profile model.

## Certification pack (M01–M09, X01–X09)

None runnable yet: M-tests need writes exposed through the gateway; X-tests need a sandbox connector.

What blocks each test is computed, not kept here: `readiness.go`, served at
`GET /v1/connectors/{id}/certification-readiness` for a Transatel connector. It
reads the adapter's operations, API version, captured fixtures and the
connector's credentials, test subscribers and registered mappings. No test can
be reported passed; that needs a run against Transatel with evidence recorded.
