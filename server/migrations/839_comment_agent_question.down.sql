-- Dropping the columns is the whole rollback: no constraint or index was
-- added on the way up.
ALTER TABLE comment DROP COLUMN IF EXISTS question_answer_comment_id;
ALTER TABLE comment DROP COLUMN IF EXISTS question_answered_at;
ALTER TABLE comment DROP COLUMN IF EXISTS question_answer;
ALTER TABLE comment DROP COLUMN IF EXISTS question;
