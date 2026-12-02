ALTER TABLE skill
    DROP COLUMN IF EXISTS visible_to,
    DROP COLUMN IF EXISTS visibility;
