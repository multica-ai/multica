-- MUL-11143: workspace deletion removes Lark/Feishu CLI app connections with
-- `workspace_id = $1` (DeleteWorkspaceLeafData). The only other index,
-- uq_lark_app_connection_owner_ws, ends with workspace_id, so it cannot serve
-- a workspace_id-only filter and that branch of the delete scans the table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_lark_app_connection_workspace ON lark_app_connection (workspace_id);
