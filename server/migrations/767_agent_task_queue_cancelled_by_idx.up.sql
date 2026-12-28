-- Account deletion (MUL-10578) clears the canceller's name snapshot from the
-- tasks the account cancelled. Partial, so it holds only cancelled tasks that
-- carry a name: small, while agent_task_queue itself is the largest table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_cancelled_by ON agent_task_queue (cancelled_by_id) WHERE cancelled_by_name IS NOT NULL;
