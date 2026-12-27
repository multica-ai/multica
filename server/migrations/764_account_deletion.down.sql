DROP TABLE IF EXISTS account_deletion;
ALTER TABLE verification_code DROP COLUMN IF EXISTS purpose;
ALTER TABLE "user" DROP COLUMN IF EXISTS deleted_at;
