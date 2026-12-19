-- The explicit intent of an issue. An issue belongs to at most one intent
-- (issue_id is the primary key). A sub-issue with no row of its own inherits
-- the nearest ancestor's intent at read time, so moving a parent moves its
-- whole subtree without rewriting every child.
--
-- No foreign keys (repo rule): issue deletion, intent deletion and workspace
-- teardown delete these rows in application code.
CREATE TABLE IF NOT EXISTS issue_intent (
    issue_id     UUID PRIMARY KEY,
    intent_id    UUID NOT NULL,
    workspace_id UUID NOT NULL,
    set_by_type  TEXT NOT NULL CHECK (set_by_type IN ('member', 'agent')),
    set_by_id    UUID NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
