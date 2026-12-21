-- MUL-11576: retire attachment's legacy foreign key to comment
-- (MUL-11569). The drop runs alone, so it holds only attachment and
-- comment (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE attachment DROP CONSTRAINT IF EXISTS attachment_comment_id_fkey;
