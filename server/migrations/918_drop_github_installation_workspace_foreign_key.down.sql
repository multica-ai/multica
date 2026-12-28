-- Deliberately do not restore the foreign key 918 dropped, as in 118, 173 and
-- 193: the application owns this cleanup in both migration directions, and
-- re-adding it would validate github_installation under lock on rollback.
SELECT 1;
