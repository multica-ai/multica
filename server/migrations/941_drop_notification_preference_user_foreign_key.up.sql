-- MUL-11571: retire notification_preference's legacy foreign key to "user"
-- (MUL-11569). Nothing deletes a user row, and the drop runs alone so it holds
-- "user" only for its own catalog update (see 936).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE notification_preference DROP CONSTRAINT IF EXISTS notification_preference_user_id_fkey;
