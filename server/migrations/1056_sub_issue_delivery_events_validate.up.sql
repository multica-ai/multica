-- Validates the CHECK 1055 added NOT VALID. A separate transaction scans under
-- SHARE UPDATE EXCLUSIVE, so normal reads and writes continue. No ACCESS
-- EXCLUSIVE operation belongs in this file.
SET LOCAL lock_timeout = '2s';

ALTER TABLE issue_child_event
 VALIDATE CONSTRAINT issue_child_event_kind_check;
