-- One row per (topic, revision); also serves the revision list and pruning.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_chat_topic_note_revision_key
    ON chat_topic_note_revision (topic_id, revision);
