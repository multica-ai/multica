-- Deliberately do not restore the foreign key 935 dropped, as in 118, 173 and
-- 193: the application owns this cleanup in both migration directions, and
-- re-adding it would validate workspace_invitation under lock on rollback.
SELECT 1;
