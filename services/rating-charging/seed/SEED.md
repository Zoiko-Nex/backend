# rating-charging — Seed Data Guide

> **Dev and test only.** The seed refuses to run unless `APP_ENV` is
> `development`, `dev`, `local`, `test` or `sandbox` (backend #115), and it
> inserts no outbox rows, so it never publishes events.

This directory contains the baseline data required to verify the rating engine in a local or staging environment.

## 1. How to apply
The seed data is idempotent and can be applied directly to the Postgres instance:
```bash
psql $POSTGRES_DSN -f seed/seed.sql
```

## 2. Seeded Entities

### Prepaid Balance Accounts
We have seeded two accounts for testing OCS flows:

| ID | Subscriber ID | Currency | Balance | Note |
|---|---|---|---|---|
| `ba000...001` | `777...001` | USD | 500,000 | Moderate balance for voice testing |
| `ba000...002` | `888...001` | USD | 1,000,000 | Large balance for data testing |

### Default Configuration
- **Currency**: USD (minor units: 100 = $1.00)
- **Status**: All accounts are `ACTIVE` by default.

## 3. Usage in Testing
Use the **Subscriber IDs** listed above when calling the `/v1/prepaid/reserve` endpoint. The service will automatically map these to the correct balance accounts.

```bash
# Example reservation against seeded subscriber
curl -X POST http://localhost:8085/v1/prepaid/reserve \
  -d '{"subscriber_id": "77700000-0000-0000-0000-000000000001", "amount": 5000}'
```
