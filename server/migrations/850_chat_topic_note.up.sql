-- The structured note kept beside a topic's history: summary, status line,
-- decisions, open questions and links, as one JSON body. A missing row is an
-- empty note at revision 0. Writes are compare-and-swap on revision.
CREATE TABLE IF NOT EXISTS chat_topic_note (
    topic_id UUID PRIMARY KEY,
    revision INTEGER NOT NULL,
    body JSONB NOT NULL,
    updated_by_type TEXT NOT NULL,
    updated_by_id UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
