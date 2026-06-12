-- Down migration: evidence-ledger
-- WARNING: In production, this migration should NEVER be run.
-- The evidence schema is append-only by design (ZN-ADR-012).
-- This file exists only to satisfy migration tooling requirements in dev/test.

DROP TRIGGER IF EXISTS trg_evidence_no_delete ON evidence.records;
DROP TRIGGER IF EXISTS trg_evidence_no_update ON evidence.records;
DROP FUNCTION IF EXISTS evidence.prevent_mutation();
DROP TABLE IF EXISTS evidence.merkle_anchors;
DROP TABLE IF EXISTS evidence.verification_log;
DROP TABLE IF EXISTS evidence.records;
DROP SEQUENCE IF EXISTS evidence.chain_sequence_seq;
DROP SCHEMA IF EXISTS evidence;
