-- Every note write is kept as a revision; the writer prunes all but the
-- newest 50 per topic in the same transaction.
CREATE TABLE IF NOT EXISTS chat_topic_note_revision (
    id UUID PRIMARY KEY,
    topic_id UUID NOT NULL,
    revision INTEGER NOT NULL,
    body JSONB NOT NULL,
    updated_by_type TEXT NOT NULL,
    updated_by_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
