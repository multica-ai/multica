-- MUL-12581: support Stage 3 funnel queries slicing new signups by channel
-- and cohort time window.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_user_acquisition_channel_created_at
    ON user_acquisition (channel, created_at DESC);
