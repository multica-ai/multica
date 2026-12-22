SET LOCAL lock_timeout='2s';
ALTER TABLE notebook_preference ADD COLUMN autonomy text NOT NULL DEFAULT 'balanced' CHECK(autonomy IN ('cautious','balanced','full')), ADD COLUMN grants text[] NOT NULL DEFAULT '{}';
CREATE TABLE action_consent (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 workspace_id uuid NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
 kind text NOT NULL,
 subject_id uuid NOT NULL,
 requester uuid NOT NULL,
 category text NOT NULL,
 operation text NOT NULL,
 digest text NOT NULL UNIQUE,
 approved boolean NOT NULL DEFAULT false,
 expires_at timestamptz NOT NULL DEFAULT now()+interval '15 minutes'
);
CREATE INDEX action_consent_subject ON action_consent(workspace_id,kind,subject_id,requester);
CREATE INDEX action_consent_expiry ON action_consent(expires_at);
