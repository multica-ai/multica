ALTER TABLE squad
    DROP COLUMN IF EXISTS handoff_round_limit,
    DROP COLUMN IF EXISTS handoff_daily_limit;
