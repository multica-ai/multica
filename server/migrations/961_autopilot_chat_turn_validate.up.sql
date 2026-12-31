-- Validates the CHECK 960 added NOT VALID. A separate transaction scans under
-- SHARE UPDATE EXCLUSIVE, so normal reads and writes continue. No ACCESS
-- EXCLUSIVE operation belongs in this file.
SET LOCAL lock_timeout = '2s';

ALTER TABLE autopilot
    VALIDATE CONSTRAINT autopilot_execution_mode_check;
