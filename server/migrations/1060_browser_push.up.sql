-- The endpoint and authentication secret are private delivery credentials.
CREATE TABLE browser_push (
    endpoint text PRIMARY KEY,
    user_id uuid NOT NULL,
    login_id text NOT NULL,
    p256dh text NOT NULL,
    auth_secret text NOT NULL,
    application_key text NOT NULL,
    expires_at timestamptz NOT NULL,
    focused_tab text NOT NULL DEFAULT '',
    focused_until timestamptz NOT NULL DEFAULT '-infinity',
    classic boolean NOT NULL DEFAULT false
);
