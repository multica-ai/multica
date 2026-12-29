-- Projects bind multiple workflows (MUL-12100).
--
-- A project's workflow options become an ordered list: the project binds an
-- issue_workflow row per entry, in the order its views offer them. The first
-- entry is the project's default workflow; project.workflow_id keeps meaning
-- exactly that (the legacy single column stays as its alias), so existing
-- readers keep working unchanged.
--
-- No foreign keys by project rule: workspace teardown cleans this table up
-- like issue_workflow, and (project_id, workflow_id) uniqueness is enforced by
-- the primary key rather than a reference. Binding writes go through the
-- project workflow handlers, which hold the project row locked and validate
-- workspace membership.
--
-- Existing projects keep their single binding: it becomes the first (and
-- initially only) entry of the list, so no project changes workflow.
CREATE TABLE IF NOT EXISTS project_workflow (
    workspace_id UUID NOT NULL,
    project_id UUID NOT NULL,
    workflow_id UUID NOT NULL,
    position INT NOT NULL CHECK (position >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, workflow_id)
);

-- The historical binding is the list's first entry.
INSERT INTO project_workflow (workspace_id, project_id, workflow_id, position)
SELECT workspace_id, id, workflow_id, 0
FROM project
WHERE workflow_id IS NOT NULL
ON CONFLICT (project_id, workflow_id) DO NOTHING;
