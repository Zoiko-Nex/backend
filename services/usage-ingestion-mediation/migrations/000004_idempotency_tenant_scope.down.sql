ALTER TABLE usage.idempotency DROP CONSTRAINT IF EXISTS idempotency_pkey;
ALTER TABLE usage.idempotency ADD CONSTRAINT idempotency_pkey PRIMARY KEY (idempotency_key);
