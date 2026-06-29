ALTER TABLE settlement.idempotency DROP CONSTRAINT IF EXISTS idempotency_pkey;
ALTER TABLE settlement.idempotency ADD CONSTRAINT idempotency_pkey PRIMARY KEY (idempotency_key);
