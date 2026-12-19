-- Deliberately do not restore the foreign keys 906 dropped, as in 118, 173 and
-- 193: the application owns this cleanup in both migration directions, and
-- re-adding them would validate both tables under lock on rollback.
SELECT 1;
