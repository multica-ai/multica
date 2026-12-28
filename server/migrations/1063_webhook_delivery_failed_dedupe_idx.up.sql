-- MUL-12503: ResumeFailedWebhookIssueDelivery looks up a trigger's earlier
-- failed deliveries by dedupe key. idx_webhook_delivery_dedupe excludes failed
-- rows, so every create_issue webhook scanned the whole table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_webhook_delivery_failed_dedupe
    ON webhook_delivery (trigger_id, dedupe_key)
    WHERE status = 'failed';
