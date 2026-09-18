ALTER TABLE integration.connector_operations
    DROP COLUMN IF EXISTS source_proposal_id,
    DROP COLUMN IF EXISTS source;

DROP TABLE IF EXISTS integration.doc_proposal_operations;
DROP TABLE IF EXISTS integration.doc_proposals;
