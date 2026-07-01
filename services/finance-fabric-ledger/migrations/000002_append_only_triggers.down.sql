DROP TRIGGER IF EXISTS trg_ledger_lines_no_delete ON finance.ledger_lines;
DROP TRIGGER IF EXISTS trg_ledger_lines_no_update ON finance.ledger_lines;
DROP TRIGGER IF EXISTS trg_journal_entries_no_delete ON finance.journal_entries;
DROP TRIGGER IF EXISTS trg_journal_entries_no_update ON finance.journal_entries;
DROP FUNCTION IF EXISTS finance.prevent_mutation();
