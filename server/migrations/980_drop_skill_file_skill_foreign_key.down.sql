-- Deliberately do not restore the foreign key 980 dropped, as in 118, 173 and
-- 193: the application owns this relationship in both migration directions,
-- and re-adding it would validate skill_file under lock on rollback.
SELECT 1;
