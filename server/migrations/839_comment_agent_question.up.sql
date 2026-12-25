-- Structured agent questions on comments (MUL-7067).
--
-- An agent can post a question card on an issue. The question stays an
-- ORDINARY comment (type 'comment'); these server-set columns mark it, so no
-- CHECK constraint is rebuilt on this hot table and no client can forge the
-- marker through the generic comment endpoint (the same reasoning as
-- quick_action_id in 239).
--
--   question                    the structured question, on the agent's comment
--   question_answer             the structured answer, on the member's reply
--   question_answered_at        when the first valid answer was accepted
--   question_answer_comment_id  that answer's comment
--
-- All four are nullable without a default, so each ADD COLUMN is
-- metadata-only. No FK per repo policy: the answer comment id is resolved in
-- application code, and a dangling id renders as an answered card.
ALTER TABLE comment ADD COLUMN IF NOT EXISTS question JSONB;
ALTER TABLE comment ADD COLUMN IF NOT EXISTS question_answer JSONB;
ALTER TABLE comment ADD COLUMN IF NOT EXISTS question_answered_at TIMESTAMPTZ;
ALTER TABLE comment ADD COLUMN IF NOT EXISTS question_answer_comment_id UUID;
