-- One provider call per Idempotency-Key (INT-API-015/016).
--
-- The platform idempotency middleware caches only 2xx responses, so an invoke
-- that ended OUTCOME_UNKNOWN (502), PENDING (202), PROVIDER_REJECTED (422) or
-- was throttled by the provider (429) ran again when retried with the same key
-- — for a provider that does not deduplicate (Nexus), a second write. The
-- gateway therefore claims the key itself, before anything is sent:
--
--   * the first request inserts the claim (IN_FLIGHT); the primary key makes
--     the claim exclusive across replicas;
--   * once the call has reached the provider, the claim is COMPLETED with the
--     result the caller was given, and every retry with the key replays it
--     without calling the provider or spending rate budget;
--   * a call refused before anything was sent releases its claim, so a retry
--     after the operator fixes the cause runs normally;
--   * the same key with a different request is refused, never replayed.
--
-- The result stored is the gateway's own summary (outcome, provider code and
-- message, invocation id) — never the provider's body, which the ledger does
-- not keep either (it routinely carries subscriber data).
--
-- Class B. Baseline (CLAUDE.md §6) deviations, deliberately: a claim is keyed
-- by what the client sent and is written once and completed once, so it has
-- no surrogate id, version, updated_*/deleted_* (never edited after completion,
-- never soft-deleted — only an unsent claim is removed), brand or jurisdiction
-- (the connector carries both), or causation/trace/evidence ids (the ledger
-- row it points at carries the evidence).

CREATE TABLE IF NOT EXISTS integration.invocation_idempotency_keys (
    tenant_id           UUID         NOT NULL,
    connector_id        UUID         NOT NULL
                            REFERENCES integration.connectors(connector_id) ON DELETE RESTRICT,
    idempotency_key     VARCHAR(255) NOT NULL,
    -- SHA-256 of what was asked: operation, path parameters, query, headers, body.
    request_fingerprint VARCHAR(64)  NOT NULL,
    state               VARCHAR(12)  NOT NULL CHECK (state IN ('IN_FLIGHT','COMPLETED')),
    invocation_id       UUID,
    result_json         JSONB,
    -- The error the first caller got, when the call ended in one.
    error_message       TEXT,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    completed_at        TIMESTAMPTZ,
    correlation_id      VARCHAR(255),
    PRIMARY KEY (tenant_id, connector_id, idempotency_key),
    CHECK ((state = 'COMPLETED') = (completed_at IS NOT NULL AND result_json IS NOT NULL))
);

COMMENT ON TABLE integration.invocation_idempotency_keys IS
    'owner:integration-ecosystem | class:B | One provider call per Idempotency-Key: claimed before dispatch, completed with the result the caller was given, replayed to every retry.';
