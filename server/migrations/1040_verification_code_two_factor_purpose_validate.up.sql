-- Validates the CHECK 1039 added NOT VALID. A separate transaction scans under
-- SHARE UPDATE EXCLUSIVE, so normal reads and writes continue. No ACCESS
-- EXCLUSIVE operation belongs in this file.
SET LOCAL lock_timeout = '2s';

ALTER TABLE verification_code
    VALIDATE CONSTRAINT verification_code_purpose_check;
