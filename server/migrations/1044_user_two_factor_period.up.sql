-- period_id tells one stretch of two-step verification being on from the
-- next: turning it off deletes the row, and turning it on again makes a new
-- one with a new value. A change that was authorized during one stretch is
-- applied only while that stretch lasts.
--
-- The table (1036) holds one row per account that has two-step verification
-- on, so giving every existing row its own value is a small rewrite.
ALTER TABLE user_two_factor
    ADD COLUMN IF NOT EXISTS period_id UUID NOT NULL DEFAULT gen_random_uuid();
