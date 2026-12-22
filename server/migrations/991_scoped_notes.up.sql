CREATE TABLE notebook_preference (
    workspace_id uuid NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK(kind IN ('personal','agent','squad','project')),
    subject_id uuid NOT NULL,
    automatic boolean NOT NULL DEFAULT true,
    PRIMARY KEY(workspace_id,kind,subject_id)
);
CREATE TABLE notebook_entry (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK(kind IN ('personal','agent','squad','project')),
    subject_id uuid NOT NULL,
    body text CHECK(length(body) BETWEEN 1 AND 240),
    fingerprint text NOT NULL,
    source_session uuid REFERENCES chat_session(id) ON DELETE SET NULL,
    learned boolean NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (source_session IS NULL OR kind='personal'),
    UNIQUE(workspace_id,kind,subject_id,fingerprint)
);
