-- Per-squad overrides of the direct handoff guards.
-- NULL inherits the workspace setting, then the built-in default.
ALTER TABLE squad
    ADD COLUMN IF NOT EXISTS handoff_round_limit INTEGER CHECK (handoff_round_limit IS NULL OR handoff_round_limit >= 1),
    ADD COLUMN IF NOT EXISTS handoff_daily_limit INTEGER CHECK (handoff_daily_limit IS NULL OR handoff_daily_limit >= 1);
