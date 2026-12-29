-- name: SubscribeBrowser :execrows
-- A page may only reclaim an endpoint if it holds both subscription keys.
INSERT INTO browser_push (endpoint, user_id, login_id, p256dh, auth_secret, application_key, expires_at, classic)
SELECT @endpoint, @user_id, @login_id, @p256dh, @auth_secret, @application_key, @expires_at, @classic
WHERE EXISTS (SELECT 1 FROM "user" u WHERE u.id = @user_id AND u.deleted_at IS NULL FOR KEY SHARE)
AND (SELECT count(*) FROM browser_push b WHERE b.user_id = @user_id AND b.expires_at > now() AND b.endpoint <> @endpoint) < 32
ON CONFLICT (endpoint) DO UPDATE
SET user_id = excluded.user_id, login_id = excluded.login_id,
    application_key = excluded.application_key, expires_at = excluded.expires_at, classic = excluded.classic,
    focused_tab = '', focused_until = '-infinity'
WHERE browser_push.p256dh = excluded.p256dh AND browser_push.auth_secret = excluded.auth_secret;

-- name: CheckBrowserPush :one
SELECT EXISTS (SELECT 1 FROM browser_push
WHERE endpoint = @endpoint AND user_id = @user_id AND login_id = @login_id
AND application_key = @application_key AND expires_at > now());

-- name: SetBrowserFocus :execrows
-- A late blur from one tab must not cancel another tab's focus.
UPDATE browser_push SET
    focused_tab = CASE WHEN @focused::boolean THEN @tab_id::text ELSE '' END,
    focused_until = CASE WHEN @focused THEN now() + interval '45 seconds' ELSE '-infinity' END,
    expires_at = @expires_at, classic = @classic
WHERE endpoint = @endpoint AND user_id = @user_id AND login_id = @login_id
AND application_key = @application_key AND (@focused OR focused_tab = @tab_id);

-- name: DeleteBrowserPush :exec
DELETE FROM browser_push WHERE user_id = @user_id AND login_id = @login_id
AND (@endpoint::text = '' OR endpoint = @endpoint);

-- name: DeleteExpiredBrowserPush :exec
DELETE FROM browser_push WHERE expires_at <= now();

-- name: ListBrowserPush :many
SELECT b.*, w.slug, u.email
FROM browser_push b
JOIN "user" u ON u.id = b.user_id AND u.deleted_at IS NULL
JOIN member m ON m.user_id = b.user_id AND m.workspace_id = @workspace_id
JOIN workspace w ON w.id = m.workspace_id
LEFT JOIN notification_preference n ON n.workspace_id = w.id AND n.user_id = b.user_id
WHERE b.user_id = @user_id AND b.application_key = @application_key
AND m.role IN ('owner','admin','member','guest')
AND (NOT @chat::boolean OR m.role <> 'guest')
AND b.expires_at > now() AND b.focused_until < now()
AND (n.preferences->>'system_notifications') IS DISTINCT FROM 'muted'
AND (NOT @chat::boolean OR (n.preferences->>'chat_replies') IS DISTINCT FROM 'muted');
