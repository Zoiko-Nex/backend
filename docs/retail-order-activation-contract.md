# Retail order activation — contract for website developers

**Brands:** Zoiko Mobile USA, DriverX Mobile
**Service:** order-management-provisioning (OMP), ZoikoNex domain 4
**Status:** backend implemented. **Website integration is not done:** the retail
website and checkout repositories were not available, so no website code has
been written or tested against this contract. §10 lists the website work.

This contract covers one job. A customer finishes checkout, and the website asks
ZoikoNex to activate the line. ZoikoNex reserves a SIM, sends the activation to
MVNO-C and reports the outcome. The website never calls MVNO-C, the Integration
Ecosystem or any provider directly.

---

## 1. Flow

```
Checkout (website) ── PSP authorises payment
      │
      ▼
POST /v1/order-activations          ← one call, Idempotency-Key
      │  validate → payment check → plan mapping → reserve SIM → order + provisioning
      ▼
201 { status: SUBMITTED | SIM_RESERVED }
      │
      ▼  (ZoikoNex sends to MVNO-C, waits for authoritative evidence)
GET /v1/order-activations/{id}      ← poll
      │
      ▼
ACTIVE (with msisdn)  |  FAILED (with failure_code)  |  REQUIRES_ATTENTION
```

## 2. Connection, authentication and tenant context

| Item | Value |
|---|---|
| Base URL | The OMP HTTP gateway for the environment (port `8083` in local stacks). Operations will provide the per-environment URL. |
| Protocol | HTTPS, JSON |
| Auth | `Authorization: Bearer <access token>`, RS256 JWT from identity-tenancy |
| Token | `POST /oauth/v1/token`, `grant_type=client_credentials`, `client_id`, `client_secret` (form-encoded). Tokens last 15 minutes. Cache one and renew it before `expires_in` runs out. |
| Credential type | A **machine** credential (identity-tenancy service account, `client_credentials`; its token carries `identity_type: Machine`). A token issued to a person is refused with `403 MACHINE_CREDENTIAL_REQUIRED`, even with the right scope. |
| Scope | `order` |
| Tenant and brand | Taken from the token's `tenant_id` and `brand_id` claims. **Never sent in the body or a header.** A token without a brand gets `403 BRAND_REQUIRED`. |
| Other headers | `Idempotency-Key` on `POST` (required), `X-Correlation-Id` (recommended: one per checkout, quoted in support cases) |

Each brand has its own machine credential, so Zoiko Mobile USA and DriverX
Mobile are separate tenants with separate brands. A DriverX credential cannot
read or create Zoiko Mobile USA activations, and the reverse is also true. Keep
the credential server-side, in the checkout backend. **It must never reach a
browser or mobile app.**

## 3. Before the call: what must already exist

1. **Customer and account.** `customer_id` and `account_id` must be ZoikoNex
   ids, created in the customer-account service and owned by your tenant.
   ZoikoNex checks this: an id you do not own gets
   `422 CUSTOMER_ACCOUNT_NOT_OWNED`.
2. **Catalogue product.** `product_id` is a ZoikoNex catalogue product of your
   brand. Operations registers a fulfilment route for it, carrying its plan and
   billing mapping. Products without a route get `422 PLAN_MAPPING_INVALID`.
3. **Payment authorisation.** Your PSP has authorised the full order amount.

## 4. Request — `POST /v1/order-activations`

```http
POST /v1/order-activations
Authorization: Bearer eyJ...
Idempotency-Key: 7f9a1c2e-4b1d-4e8a-9c55-0d1f2a3b4c5d
X-Correlation-Id: 0b8e6f3a-2c4d-4f6e-8a1b-3c5d7e9f1a2b
Content-Type: application/json
```

```json
{
  "external_order_reference": "WEB-100045",
  "customer_id": "11111111-2222-4333-8444-555555555555",
  "account_id": "66666666-7777-4888-9999-000000000000",
  "catalog_version_id": "2026-12",
  "product_id": "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
  "items": [
    { "product_id": "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee", "quantity": 1, "amount_minor_units": 3900 }
  ],
  "sim_type": "ESIM",
  "postal_code": "98101",
  "emergency_address": {
    "street1": "100 Example St", "city": "Seattle", "state": "WA", "postal_code": "98101"
  },
  "payment": {
    "provider": "your-psp",
    "authorization_reference": "auth_synthetic_000123",
    "amount_minor_units": 3900,
    "currency_code": "USD"
  }
}
```

All values above are synthetic.

| Field | Required | Rule |
|---|:---:|---|
| `external_order_reference` | ✅ | Your order number, at most 128 characters. Unique per brand: it is the key for deduplication and lookup. |
| `customer_id`, `account_id` | ✅ | ZoikoNex UUIDs (§3). |
| `catalog_version_id` | ✅ | The catalogue version the customer bought from. |
| `product_id` | ✅ | The plan being activated. Must also appear in `items`. |
| `items[]` | ✅ | At least one: `product_id`, `quantity` ≥ 1, `amount_minor_units` ≥ 0 (integer cents), `offer_id` optional. |
| `sim_type` | ✅ | `PHYSICAL` or `ESIM`. |
| `iccid` | – | Only when the customer already holds a specific physical SIM, for example one shipped earlier or sold in a store. That SIM must be in your brand's verified stock, or the call gets `409 SIM_NOT_AVAILABLE`. Leave it out and ZoikoNex picks a SIM. |
| `postal_code` | ✅ | Five-digit US ZIP. The number is allocated from it. |
| `emergency_address` | – | E911 address: `street1`, `street2?`, `city`, two-letter `state`, five-digit `postal_code`. |
| `payment.authorization_reference` | ✅ | The PSP authorisation id: printable characters, no spaces, at most 255. Without it nothing is created: `422 PAYMENT_NOT_AUTHORIZED`. One authorisation pays for **one** order: reusing it for another order, under any brand or tenant, gets `409 PAYMENT_REFERENCE_REUSED`. |
| `payment.amount_minor_units` | ✅ | Must equal Σ `amount_minor_units × quantity`, or the call gets `422 PAYMENT_AMOUNT_MISMATCH`. |
| `payment.currency_code` | ✅ | ISO 4217, three letters, e.g. `USD`. The order is created in this currency. |
| `payment.provider` | ✅ | The PSP's name (printable, no spaces, at most 64), recorded with the reference. Without it: `422 PAYMENT_NOT_AUTHORIZED`. |
| `country_code`, `jurisdiction_code` | – | `country_code` defaults to `US`. |

Unknown fields are rejected (`400 INVALID_JSON`), so a misspelt field can never
be ignored without notice.

**Payment (Retail PSP Reference model).** ZoikoNex records the PSP provider,
reference, amount and currency, checks that the amount equals the order total,
and refuses a reference already used for another order. **ZoikoNex does not and
cannot verify the authorisation with your PSP.** It trusts your server's machine
credential to send only orders your PSP has authorised. So:

- call this API only from your server, after your server has confirmed the
  authorisation with your PSP;
- never relay a "payment succeeded" flag from the browser. There is no such
  field: any `status`, `paid` or similar field is refused (`400 INVALID_JSON`).

Capture, voids and refunds stay in your PSP flow.

## 5. SIM selection and reservation

- ZoikoNex reserves one SIM from **your brand's own stock** of the requested
  `sim_type`. It only uses stock that was imported from an approved MVNO-C export
  and verified SIM by SIM. Zoiko Mobile USA and DriverX stock are never shared.
- The reservation is atomic. Two simultaneous orders never get the same SIM.
- When no SIM is free, the whole request is rolled back: no order, no
  reservation. The response is `409 NO_SIM_AVAILABLE`, and operations must top
  up stock.
- The SIM stays reserved until the outcome is known, including when the
  provider's answer is delayed or lost. It goes back to stock only after a
  definite rejection.
- A SIM that still carries a customer, subscriber, order or phone number is
  never reserved, even if it is in stock and verified. Existing associations
  are never overwritten.
- The response includes the chosen `iccid`. For a `PHYSICAL` order shipped later,
  this is the SIM to ship.
- **eSIM profiles:** this API does not return an eSIM activation code or QR
  code. Delivering the eSIM profile to the customer is outside this contract
  (§10).

## 6. Response

`201 Created` for a new activation, and `200 OK` when the same order was already
submitted. Both use the same body:

```json
{
  "id": "5d1e...-activation-id",
  "external_order_reference": "WEB-100045",
  "status": "SUBMITTED",
  "order_id": "…",
  "provisioning_id": "…",
  "sim_type": "ESIM",
  "iccid": "8901260000000000000",
  "provider_status": "PENDING",
  "provider_reference": "…",
  "next_check_at": "2026-12-18T10:15:30Z",
  "submitted_at": "2026-12-18T10:15:15Z",
  "created_at": "2026-12-18T10:15:14Z",
  "updated_at": "2026-12-18T10:15:15Z"
}
```

| `status` | Show the customer | Terminal |
|---|---|:---:|
| `SIM_RESERVED` | "Activating…" — accepted, not yet sent | – |
| `SUBMITTED` | "Activating…" — sent to the network, awaiting confirmation | – |
| `ACTIVE` | Active. `msisdn` (the phone number) and `confirmed_at` are present. | ✅ |
| `FAILED` | Not activated. `failure_code` and `failure_reason` are present (§8). | ✅ |
| `REQUIRES_ATTENTION` | "Still processing, we'll be in touch". ZoikoNex has had no definite answer for 45 minutes and operations are reconciling it. It can still become `ACTIVE` or `FAILED`. | – |

**`201` does not mean the line is active.** A provider's HTTP success is never
treated as activation. `ACTIVE` is set only on authoritative evidence: an
authenticated MVNO-C callback matched to this SIM, or a network subscriber
lookup that reads ACTIVE. `msisdn` appears only on `ACTIVE`.

## 7. Getting the outcome: polling

There is no webhook to the website yet. Poll:

- `GET /v1/order-activations/{id}`, or
- `GET /v1/order-activations?external_order_reference=WEB-100045`, which works
  even if you lost the `id`.

Recommended: poll every 10 seconds for the first 2 minutes, then every 30
seconds. Stop on `ACTIVE` or `FAILED`. Most activations settle within minutes.
ZoikoNex's own checks back off up to 5 minutes, and after 45 minutes an
activation becomes `REQUIRES_ATTENTION`. Keep polling it at a low rate, for
example every 5 minutes, or hand it to your order-status page.

## 8. Errors and retry

Every error uses the ZoikoNex envelope:

```json
{ "code": "NO_SIM_AVAILABLE", "message": "…", "details": {}, "correlation_id": "…", "retryable": false }
```

| HTTP | `code` | Meaning | What to do |
|---|---|---|---|
| 400 | `INVALID_INPUT`, `INVALID_JSON` | The request is malformed. `message` names the field. | Fix the request. Do not retry as-is. |
| 401 | — | The token is missing or expired. | Get a new token and retry. |
| 403 | `BRAND_REQUIRED` | The credential has no brand. | Ask operations to fix the credential. |
| 403 | `MACHINE_CREDENTIAL_REQUIRED` | The token was issued to a person, not your server's service account. | Use the brand's machine credential. |
| 404 | `NOT_FOUND` | No such activation for your brand. | — |
| 409 | `EXTERNAL_REFERENCE_CONFLICT` | This `external_order_reference` was already used with a **different** body. | Do not reuse order numbers. Fetch the existing one by reference. |
| 409 | `PAYMENT_REFERENCE_REUSED` | This PSP authorisation already backs another order. Nothing was created. | Authorise this order separately. |
| 409 | `NO_SIM_AVAILABLE` | No verified SIM of that type in your stock. Nothing was created. | Tell the customer and alert operations. Retry after restock with the same body. |
| 409 | `SIM_NOT_AVAILABLE` | The named `iccid` is not in your verified free stock. | Check the ICCID. |
| 400 | `MISSING_IDEMPOTENCY_KEY` | No `Idempotency-Key` header. | Send one: one key per order, reused on every retry of that order. |
| 409 | `IDEMPOTENCY_IN_PROGRESS` | The first request with this key is still running. | Wait a few seconds, then retry or fetch by reference. |
| 409 | `IDEMPOTENCY_OUTCOME_UNKNOWN` | An earlier request with this key was interrupted. | Fetch by `external_order_reference`. Do not change the order number. |
| 422 | `IDEMPOTENCY_KEY_REUSED` | The same key was sent with a different body. | Use a new key only for a genuinely different order. |
| 422 | `PAYMENT_NOT_AUTHORIZED` | `payment.authorization_reference` is missing. | Authorise first. |
| 422 | `PAYMENT_AMOUNT_MISMATCH` | The payment amount does not equal the order total. | Fix the totals. |
| 422 | `PLAN_MAPPING_INVALID` | The product has no registered plan or billing mapping for your brand. | Alert operations. Do not retry. |
| 422 | `CUSTOMER_ACCOUNT_NOT_OWNED` | The customer or account is not yours. | Fix the ids. |
| 503 | `ACTIVATION_UNAVAILABLE`, `OWNERSHIP_LOOKUP_UNAVAILABLE` | A temporary dependency outage. Nothing was activated. | Retry with backoff, same body and same `Idempotency-Key`. |
| 5xx / timeout | — | The outcome is unknown. | **Retry with the same body and `Idempotency-Key`, or fetch by `external_order_reference`.** Never change the order number to "try again". |

**Retry safety and lost responses.** Your order number is the recovery key:

| You retry with… | You get |
|---|---|
| the same `Idempotency-Key` and same body | The first response replayed exactly as it was then (usually `201` with `SUBMITTED`). Read the current state with `GET`. |
| a new `Idempotency-Key`, same body | `200` with the existing activation, in its current state. |
| the same `external_order_reference`, a different body | `409 EXTERNAL_REFERENCE_CONFLICT`. |
| nothing: `GET /v1/order-activations?external_order_reference=…` | The activation if it was created (`200`), or `404` if it was not, in which case submit again. |

None of these creates a second order, reserves a second SIM or sends a second
activation to the network, including double-clicks, concurrent retries and a
ZoikoNex restart. Behind the scenes ZoikoNex uses its own per-activation key
towards the network, separate from yours, and never re-sends an activation whose
outcome is unknown.

`failure_code` on a `FAILED` activation:

| `failure_code` | Meaning | Customer action |
|---|---|---|
| `PROVIDER_REJECTED` | The network refused the activation. | Support follow-up. The order is failed, so void or refund the payment authorisation. |
| `PLAN_MAPPING_INVALID` | The plan mapping was refused before anything was sent. | Operations fix. Void or refund the authorisation. |
| `PROVIDER_REQUEST_INVALID` | The activation request was refused before sending. | Support follow-up. Void or refund the authorisation. |

ZoikoNex does not void or refund your PSP authorisation. On `FAILED`, your
checkout must void or refund it.

## 9. Things the website must not do

- Call MVNO-C, Nexus, the Integration Ecosystem, or any `/v1/providers/...` or
  `/v1/connectors/...` route.
- Treat `201` or `SUBMITTED` as activated, or show a phone number before
  `ACTIVE`.
- Send `tenant_id` or `brand_id`. They come from the token.
- Change `external_order_reference` to force a retry.
- Expose the machine credential or token to the browser.
- Send real card data. Only the PSP's authorisation reference is accepted.
- Forward a browser's claim that payment succeeded, or call this API from the
  browser.
- Reuse one PSP authorisation for two orders.

## 10. Website developer work (not done — repositories unavailable)

1. Server-side token client for the brand's credential (client-credentials,
   cached, renewed before expiry).
2. Create or look up the ZoikoNex customer and account (customer-account
   service) and keep their ids with the shop customer.
3. Map shop plans to ZoikoNex `product_id` and `catalog_version_id`, per brand.
4. After PSP authorisation, call `POST /v1/order-activations`: Idempotency-Key
   and the order number as `external_order_reference`, with prices in integer
   cents.
5. Poll the status (§7) and drive the order-status page and emails from it.
   Show the number only on `ACTIVE`.
6. On `FAILED`, void or refund the PSP authorisation. On `REQUIRES_ATTENTION`,
   show "processing" and do not resubmit.
7. Handle every error in §8, especially `NO_SIM_AVAILABLE` and lost responses
   (fetch by reference).
8. Physical SIM orders: ship the SIM whose `iccid` is returned. eSIM orders:
   agree with ZoikoNex how the eSIM profile or QR code reaches the customer.
   This API does not return it.
9. End-to-end test against the UAT environment with registered test SIMs, for
   both brands, before production.

## 11. Operations prerequisites (ZoikoNex side)

These are not website tasks, but activation does not work until they are done
for each brand:

- An identity service account for the website, with scope `order`. A separate
  account for OMP → Integration Ecosystem, with scope `integration:provider:invoke`.
- Brand enrolled in product routing. Each sold product has an `API` route with
  its `plan_reference` and `billing_reference`, and the Integration Ecosystem
  has the matching plan and billing mappings for the brand's MVNO-C connection.
- SIM stock imported from the approved MVNO-C export
  (`POST /v1/sim-inventory/imports`, scope `order:sim-inventory`). Each ICCID is
  then recorded `VERIFIED` with an evidence reference
  (`POST /v1/sim-inventory/verifications`). Zoiko Mobile USA's existing stock is
  synchronised this way, not recreated. DriverX has its own export.
- The brand's MVNO-C connection is certified and active, or in UAT with
  registered test SIMs. Its callbacks are configured.
