-- ZN-ADR-011 / CLAUDE.md §8 OCS: a prepaid balance and its reserved hold can
-- never be negative. The application layer already rejects overspend, but the DB
-- is the last line of defence: a bug or out-of-band write must not be able to
-- persist a negative balance. These CHECK constraints make it impossible.

ALTER TABLE rating.balance_accounts
    ADD CONSTRAINT chk_balance_non_negative CHECK (balance_minor_units >= 0);

ALTER TABLE rating.balance_accounts
    ADD CONSTRAINT chk_reserved_non_negative CHECK (reserved_minor_units >= 0);
