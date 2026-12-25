DROP TABLE IF EXISTS project_channel_reader;
DROP TABLE IF EXISTS project_channel_post;
ALTER TABLE project DROP COLUMN IF EXISTS channel_checkin_user_id;
