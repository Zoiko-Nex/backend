# Transatel adapter — Zoiko Mobile UK (EE via Transatel)

Issue: Zoiko-Nex/backend#72 · Handoff: ZN-INT-MVNO-001 v2.0 §5C · Route tier: T1

## Status

| Area | State |
|---|---|
| `provisioning.subscriber.get` | Implemented; field names unverified |
| Writes (activate, suspend, restore, swap, port) | Not exposed — the canonical gateway refuses provisioning writes |
| eSIM profile lifecycle | Not started — needs new canonical operations (see below) |
| Authentication | Not in the adapter by design. Needs `OAUTH2_CLIENT_CREDENTIALS` in the invocation gateway — tracked in #67 |
| Contract fixtures | None — see `testdata/README.md` |

## Dependencies on other issues

- **#67** — OAuth2 client-credentials auth. Until it lands, a Transatel connector
  is refused by the invocation gateway with `ErrUnsupportedAuth`.
- **#71** — two-tenant isolation test (gate before release).
- **#66** — *not* a blocker: routing is per tenant, and Zoiko Mobile UK has one
  provisioning connector.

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
10. Does the API accept an idempotency key on writes? Rate limits?

## eSIM profile lifecycle (to design)

§5C requires subscriber lifecycle and eSIM profile lifecycle to be separate.
Proposed canonical operations (contract change, ED-2026-08 change process):
`provisioning.esim_profile.get`, `.release`, `.resend`. Not added until the UK
pack confirms the profile model.

## Certification pack (M01–M09, X01–X09)

None runnable yet: M-tests need writes; X-tests need a sandbox connector.
Track blocked/unavailable cases explicitly rather than marking them passed.
