-- Deliberately do not restore the foreign key 1021 dropped, as in 118, 173 and
-- 193: the application owns this relationship in both migration directions,
-- and re-adding it would validate daemon_connection under lock on rollback.
SELECT 1;
