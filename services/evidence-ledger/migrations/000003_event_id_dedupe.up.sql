-- Idempotent append keyed by event_id (CLAUDE.md P1-4: "events dedupe on
-- event_id").
--
-- A producer that appends evidence and then fails to commit its own state
-- (or loses the response) must be able to retry without writing a second
-- evidence record for the same fact. The producer supplies a stable event_id;
-- a second append with the same (tenant_id, producer_service, event_id) returns
-- the existing record instead of extending the chain (usecase.AppendUseCase).
-- This index is what makes that guarantee hold under concurrent retries.
--
-- Partial: records appended without an event_id (every producer before
-- issue #68) are unaffected and may still repeat.
CREATE UNIQUE INDEX IF NOT EXISTS uq_evidence_producer_event
    ON evidence.records (tenant_id, producer_service, event_id)
    WHERE event_id IS NOT NULL;
