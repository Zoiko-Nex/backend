-- ZN-ADR / CLAUDE.md §7 Class A: the general ledger is append-only. Corrections
-- are made by posting a reversing entry, NEVER by UPDATE or DELETE of a posted
-- journal entry or ledger line. Until now this was enforced only by convention
-- (the domain has no Update method); this migration makes it a hard DB invariant,
-- mirroring the evidence-ledger immutability triggers (evidence.prevent_mutation).

CREATE OR REPLACE FUNCTION finance.prevent_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION
        'FINANCE_LEDGER_IMMUTABILITY_VIOLATION: finance.% is append-only (Class A). '
        'UPDATE and DELETE are prohibited — correct via a reversing entry. '
        'Row id: %',
        TG_TABLE_NAME,
        COALESCE(OLD.journal_entry_id::text, OLD.ledger_line_id::text, '<unknown>');
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_journal_entries_no_update
    BEFORE UPDATE ON finance.journal_entries
    FOR EACH ROW EXECUTE FUNCTION finance.prevent_mutation();

CREATE TRIGGER trg_journal_entries_no_delete
    BEFORE DELETE ON finance.journal_entries
    FOR EACH ROW EXECUTE FUNCTION finance.prevent_mutation();

CREATE TRIGGER trg_ledger_lines_no_update
    BEFORE UPDATE ON finance.ledger_lines
    FOR EACH ROW EXECUTE FUNCTION finance.prevent_mutation();

CREATE TRIGGER trg_ledger_lines_no_delete
    BEFORE DELETE ON finance.ledger_lines
    FOR EACH ROW EXECUTE FUNCTION finance.prevent_mutation();
