-- Comment lists hydrate the Telepathy card on its carrier comment.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_telepathy_message_comment
    ON telepathy_message (comment_id) WHERE comment_id IS NOT NULL;
