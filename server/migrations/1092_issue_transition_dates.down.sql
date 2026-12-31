SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue
    DROP COLUMN IF EXISTS start_date_considered,
    DROP COLUMN IF EXISTS due_date_considered;
