-- MUL-11576: retire comment's legacy self-referencing foreign key on parent_id
-- (MUL-11569). The drop runs alone, so it holds only comment (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE comment DROP CONSTRAINT IF EXISTS comment_parent_id_fkey;
