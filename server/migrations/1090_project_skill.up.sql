-- Bind existing workspace skills. A fresh binding ID distinguishes a re-add
-- from the grant recorded by an earlier task, even for the same skill.
CREATE TABLE project_skill (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    skill_id uuid NOT NULL,
    binding_id uuid NOT NULL DEFAULT gen_random_uuid(),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, project_id, skill_id)
);
