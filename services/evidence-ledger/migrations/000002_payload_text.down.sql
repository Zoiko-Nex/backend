ALTER TABLE evidence.records
    ALTER COLUMN payload_json TYPE JSONB USING payload_json::jsonb;
