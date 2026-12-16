-- Waiting reports by delegated issue: the status trigger in 843 and the
-- pending-report notice in a delegate's run both look them up this way.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_report_back_waiting
    ON report_back (issue_id) WHERE final_at IS NULL;
