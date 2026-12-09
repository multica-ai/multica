-- Validate the comment_pinned_consistency constraint that migration 779 added
-- NOT VALID. This takes SHARE UPDATE EXCLUSIVE while scanning comment, which
-- permits normal SELECT/INSERT/UPDATE/DELETE traffic to continue — the whole
-- point of splitting the two steps across migration files.
--
-- 779 added the three columns as NULL, so every pre-existing row satisfies the
-- constraint and this scan cannot fail. On a database that already ran the
-- earlier single-file 779, the constraint is already valid and this is a no-op.
ALTER TABLE comment VALIDATE CONSTRAINT comment_pinned_consistency;
