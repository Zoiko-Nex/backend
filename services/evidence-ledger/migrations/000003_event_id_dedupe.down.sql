-- Dropping the index removes the database guarantee behind idempotent
-- append-by-event_id. Records are untouched (evidence.records is append-only).
DROP INDEX IF EXISTS evidence.uq_evidence_producer_event;
