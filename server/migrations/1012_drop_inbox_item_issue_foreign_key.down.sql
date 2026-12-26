-- Deliberately do not restore the foreign key 1012 dropped, as in 118, 173 and
-- 193: the application owns this relationship in both migration directions,
-- and re-adding it would validate inbox_item under lock on rollback.
SELECT 1;
