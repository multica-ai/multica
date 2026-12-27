-- Deliberately do not restore the foreign key 1013 dropped, as in 118, 173 and
-- 193: the application owns this relationship in both migration directions,
-- and re-adding it would validate issue under lock on rollback.
SELECT 1;
