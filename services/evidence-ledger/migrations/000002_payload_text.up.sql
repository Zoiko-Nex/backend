-- ADR-012 fix: store payload_json as TEXT not JSONB.
--
-- JSONB normalizes JSON on write (adds spaces, may reorder keys) which
-- changes the byte sequence and breaks SHA-256 hash verification.
-- TEXT preserves the exact bytes that were signed, so payload_hash
-- always matches sha256(payload_json).

ALTER TABLE evidence.records
    ALTER COLUMN payload_json TYPE TEXT USING payload_json::text;
