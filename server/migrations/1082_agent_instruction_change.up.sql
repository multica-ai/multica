-- Changes to an agent's instructions that a run submitted and its person has
-- not decided on yet (MUL-12583). Runs cannot verify, so on a machine that
-- asks for two-step verification their change waits here. A row is never
-- updated: it goes away when it is confirmed, rejected, replaced by a newer
-- one or a day old. That keeps the table to a handful of rows.
CREATE TABLE IF NOT EXISTS agent_instruction_change (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    agent_id UUID NOT NULL,
    -- The person behind the run, who alone may decide.
    user_id UUID NOT NULL,
    submitted_by_agent_id UUID NOT NULL,
    submitted_by_task_id UUID NOT NULL,
    -- What the agent had when this was submitted. It must still have it when
    -- the change is confirmed.
    base_instructions TEXT NOT NULL,
    instructions TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, id)
);
