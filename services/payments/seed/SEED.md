# payments — Seed Data

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

Aligned with the identity-tenancy seed tenant **Acme Telecom**:

| | Value |
|---|---|
| `tenant_id` | `1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d` |
| `brand_id` | `9f8e7d6c-5b4a-3f2e-1d0c-9b8a7f6e5d4c` |

Apply: `go run ./seed` (or `psql "$POSTGRES_DSN" -f seed/seed.sql`). Idempotent.

## Seeded payment intents

| payment_intent_id | rail | provider | status | amount | notes |
|---|---|---|---|---|---|
| `ea100001-0000-4000-8000-000000000001` | CARD | STRIPE | `CAPTURED` | $100.00 USD | refundable + settleable; has event trail |
| `ea100002-0000-4000-8000-000000000002` | CARD | STRIPE | `AUTHORISED` | $42.50 USD | capturable / voidable |
| `ea100003-0000-4000-8000-000000000003` | MOBILE_MONEY | MTN_MOMO | `CREATED` | $250.00 USD | async rail; `provider_payment_id = sim_pay000030000` — confirm via webhook |

PCI: intents carry only tokenised `payment_method_token` references (e.g.
`pm_seed_visa_4242`) — never raw card data.

## Exercising the lifecycle

- Capture the authorised intent: `POST /v1/payment-intents/ea100002-…/capture`
- Refund the captured intent: `POST /v1/payment-intents/ea100001-…/refunds`
- Settle the captured intent: `POST /v1/payment-intents/ea100001-…/settlements`
- Confirm the mobile-money intent by webhook:
  `POST /v1/webhooks/mtn_momo` with
  `{"tenant_id":"1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d","provider_event_id":"evt-momo-1","kind":"AUTHORISED","provider_payment_id":"sim_pay000030000"}`
