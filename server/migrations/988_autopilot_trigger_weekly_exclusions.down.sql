ALTER TABLE autopilot_trigger
    DROP COLUMN IF EXISTS exclude_holidays,
    DROP COLUMN IF EXISTS exclude_swap_workdays;
