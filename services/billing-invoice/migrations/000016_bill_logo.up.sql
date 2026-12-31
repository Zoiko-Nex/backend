-- The brand's logo on its bills (#61 item 3). It is part of a version of the bill
-- details, so an issued bill keeps the logo it was issued with. Empty: no logo.
ALTER TABLE billing.bill_details ADD COLUMN logo BYTEA NOT NULL DEFAULT ''::bytea
    CHECK (octet_length(logo) <= 6000000);
