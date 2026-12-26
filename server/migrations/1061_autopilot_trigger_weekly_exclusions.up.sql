ALTER TABLE autopilot_trigger
    ADD COLUMN IF NOT EXISTS exclude_holidays boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS exclude_swap_workdays boolean NOT NULL DEFAULT false;
