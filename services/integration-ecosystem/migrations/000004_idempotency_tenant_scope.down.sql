ALTER TABLE integration.idempotency DROP CONSTRAINT IF EXISTS idempotency_pkey;
ALTER TABLE integration.idempotency ADD CONSTRAINT idempotency_pkey PRIMARY KEY (idempotency_key);
