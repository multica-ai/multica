-- MUL-11576: retire comment_reaction's legacy foreign key to comment
-- (MUL-11569). The drop runs alone, so it holds only comment_reaction and
-- comment (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE comment_reaction DROP CONSTRAINT IF EXISTS comment_reaction_comment_id_fkey;
