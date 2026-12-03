-- Keep delivery separate from run completion. References to issues, tasks and
-- results deliberately have no foreign keys: registration must not lock a
-- task or issue, and a deleted result must not permit a duplicate delivery.
CREATE TABLE task_delivery_intent (
    workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    idempotency_key TEXT NOT NULL CHECK (char_length(idempotency_key) BETWEEN 1 AND 255),
    task_id UUID NOT NULL,
    issue_id UUID NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('comment', 'attachment', 'status')),
    fingerprint BYTEA NOT NULL,
    payload JSONB NOT NULL,
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'delivered', 'failed', 'needs_review')),
    result_id UUID,
    attempts INTEGER NOT NULL DEFAULT 1,
    last_error TEXT,
    PRIMARY KEY (workspace_id, idempotency_key)
);

CREATE INDEX task_delivery_comment_by_run ON task_delivery_intent (task_id, issue_id) WHERE kind = 'comment';
