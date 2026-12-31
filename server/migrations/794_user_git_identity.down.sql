ALTER TABLE "user"
    DROP COLUMN IF EXISTS git_email,
    DROP COLUMN IF EXISTS git_name,
    DROP COLUMN IF EXISTS github_login,
    DROP COLUMN IF EXISTS github_user_id;
