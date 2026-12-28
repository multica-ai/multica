-- Codes of the removed purpose are deleted: they expire within minutes and
-- nothing can redeem them once the purpose is gone. The narrower CHECK goes
-- back NOT VALID so no scan runs under ACCESS EXCLUSIVE; the DELETE in the same
-- transaction already made every row satisfy it.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE verification_code
    DROP CONSTRAINT IF EXISTS verification_code_purpose_check;

DELETE FROM verification_code
WHERE purpose = 'two_factor';

ALTER TABLE verification_code
    ADD CONSTRAINT verification_code_purpose_check
        CHECK (purpose IN ('login', 'account_deletion')) NOT VALID;
