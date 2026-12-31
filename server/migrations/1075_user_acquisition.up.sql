-- MUL-12581: persist first-touch acquisition attribution per user at signup.
-- Kept in a 1:1 satellite table (no foreign key per repository migration rules)
-- so the hot "user" table and /api/me responses remain unchanged.
CREATE TABLE IF NOT EXISTS user_acquisition (
    user_id UUID PRIMARY KEY,
    channel TEXT NOT NULL DEFAULT 'direct',
    utm_source TEXT,
    utm_medium TEXT,
    utm_campaign TEXT,
    utm_content TEXT,
    utm_term TEXT,
    referrer_host TEXT,
    landing_path TEXT,
    signup_surface TEXT NOT NULL DEFAULT 'unknown',
    raw_source TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
