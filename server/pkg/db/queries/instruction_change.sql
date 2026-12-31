-- Changes to an agent's instructions that wait for the person behind the run
-- that submitted them (MUL-12583). See
-- server/internal/service/instruction_change.go for the rules. No query here
-- updates a row: what the person reads is what takes effect.

-- name: CreateInstructionChange :one
INSERT INTO agent_instruction_change (
    workspace_id, agent_id, user_id, submitted_by_agent_id, submitted_by_task_id, base_instructions, instructions
) VALUES (
    @workspace_id, @agent_id, @user_id, @submitted_by_agent_id, @submitted_by_task_id, @base_instructions, @instructions
)
RETURNING *;

-- name: GetInstructionChangeForUser :one
SELECT * FROM agent_instruction_change
WHERE id = @id AND workspace_id = @workspace_id AND user_id = @user_id
  AND created_at > now() - interval '24 hours';

-- name: ListInstructionChangeIDs :many
-- What a newer change to the same agent by the same person's runs replaces.
SELECT id FROM agent_instruction_change WHERE agent_id = @agent_id AND user_id = @user_id;

-- name: ListExpiredInstructionChangeIDs :many
SELECT id FROM agent_instruction_change
WHERE created_at <= now() - interval '24 hours'
ORDER BY created_at
LIMIT @max_rows;

-- name: TakeInstructionChanges :many
-- The only way a change ends, whatever the reason: it also deals with the
-- inbox row that asked about it.
WITH taken AS (
    DELETE FROM agent_instruction_change WHERE agent_instruction_change.id = ANY(@ids::uuid[]) RETURNING *
), notices AS (
    UPDATE inbox_item i SET archived = true, snoozed_until = NULL, snoozed_at = NULL, returned_at = NULL
    FROM taken
    WHERE i.workspace_id = taken.workspace_id AND i.recipient_type = 'member' AND i.recipient_id = taken.user_id
      AND i.type = 'instruction_change_requested' AND i.archived = false
      AND i.details->>'change_id' = taken.id::text
)
SELECT id, workspace_id, user_id FROM taken;
