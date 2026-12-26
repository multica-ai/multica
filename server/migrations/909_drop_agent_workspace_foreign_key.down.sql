-- Deliberately do not restore the foreign key 909 dropped, as in 118, 173 and
-- 193: the application owns this cleanup in both migration directions, and
-- re-adding it would validate agent under lock on rollback.
SELECT 1;
