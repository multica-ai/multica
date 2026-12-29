-- Limits whose rejection notice managers already received in this period
-- (MUL-12471). Only gates without a period table of their own mark their
-- notices here; storage_bytes is the first.
ALTER TABLE entitlement_limit_overage
    ADD COLUMN IF NOT EXISTS rejection_notified_limits BIGINT[] NOT NULL DEFAULT '{}';
