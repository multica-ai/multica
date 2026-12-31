DROP TABLE IF EXISTS verification_code_lockout;

ALTER TABLE verification_code
    ALTER COLUMN code DROP DEFAULT,
    DROP COLUMN IF EXISTS code_hash;
