ALTER TABLE reporting.idempotency DROP CONSTRAINT IF EXISTS idempotency_pkey;
ALTER TABLE reporting.idempotency ADD CONSTRAINT idempotency_pkey PRIMARY KEY (idempotency_key);
