-- Turning two-step verification on asks for a fresh emailed code first
-- (MUL-11964). Like account deletion, that code has its own purpose, so a
-- sign-in code can never be used for it and the flows never invalidate each
-- other's codes.
--
-- The wider CHECK is added NOT VALID so no table scan runs under ACCESS
-- EXCLUSIVE: every existing row already satisfies the narrower check it
-- replaces. 1040 validates it in its own transaction.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE verification_code
    DROP CONSTRAINT IF EXISTS verification_code_purpose_check,
    ADD CONSTRAINT verification_code_purpose_check
        CHECK (purpose IN ('login', 'account_deletion', 'two_factor')) NOT VALID;
