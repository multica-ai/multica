-- A blank date does not say whether the first eligible transition already
-- happened. Remember it even when a person supplied or cleared the date.
-- Existing issues participate prospectively, without rewriting their dates.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue
    ADD COLUMN IF NOT EXISTS start_date_considered boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS due_date_considered boolean NOT NULL DEFAULT false;
