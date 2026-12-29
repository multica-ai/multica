-- Why a storage cleanup preview listed an attachment (MUL-12548): true when
-- nothing used it, false when its issue was done or closed. The cleanup asks
-- that same question again before deleting, so an attachment shown as unused is
-- not deleted because its issue has closed since. Every preview saved before
-- this column listed attachments of done or closed issues only.
ALTER TABLE storage_cleanup_preview_attachment
    ADD COLUMN IF NOT EXISTS unused BOOLEAN NOT NULL DEFAULT FALSE;
