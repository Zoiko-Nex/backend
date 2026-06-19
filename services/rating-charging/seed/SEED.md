# rating-charging — Seed Data Guide

Seeds one prepaid balance account (Acme Telecom subscriber) and one postpaid
rated charge so the frontend and integration tests have real data to work with.

---

## 1. How to apply the seed

```bash
# 1. Run migrations
migrate -path migrations \
  -database "${POSTGRES_DSN}&x-migrations-table=rating_schema_migrations" up

# 2. Start the service
POSTGRES_DSN="postgresql://postgres:zoikonex_dev_secret@localhost:5432/zoikonex?sslmode=disable" \
  go run ./cmd/server &

# 3. Run seed
go run ./seed
```

---

## 2. Fixed IDs

| Resource | ID |
|---|---|
| Tenant | `10000000-0000-0000-0000-000000000001` |
| Brand | `20000000-0000-0000-0000-000000000001` |
| Subscriber | `30000000-0000-0000-0000-000000000001` |
| Account | `40000000-0000-0000-0000-000000000001` |
| Customer | `50000000-0000-0000-0000-000000000001` |

---

## 3. Seeded data

- **Balance account** — `10 000` USD minor units (= $100.00), status `ACTIVE`
- **Postpaid rated charge** — `2 500` USD minor units for 10 MB data usage

---

## 4. Sample requests

```bash
TENANT=10000000-0000-0000-0000-000000000001

# Create balance account
curl -s -X POST http://localhost:8085/v1/balance-accounts \
  -H 'Content-Type: application/json' \
  -H "X-Tenant-ID: $TENANT" \
  -d '{"brand_id":"20000000-0000-0000-0000-000000000001","subscriber_id":"30000000-0000-0000-0000-000000000001","account_id":"40000000-0000-0000-0000-000000000001","customer_id":"50000000-0000-0000-0000-000000000001","currency_code":"USD","initial_balance":10000}' | jq .

# Reserve prepaid balance
curl -s -X POST http://localhost:8085/v1/prepaid/reserve \
  -H 'Content-Type: application/json' \
  -H "X-Tenant-ID: $TENANT" \
  -d '{"subscriber_id":"30000000-0000-0000-0000-000000000001","idempotency_key":"smoke-reserve-001","currency_code":"USD","amount_minor_units":500}' | jq .
```

---

## 5. Smoke test

```bash
bash ./scripts/smoke_test.sh
```
