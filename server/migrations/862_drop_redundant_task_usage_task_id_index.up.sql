-- MUL-11360: idx_task_usage_task_id (task_id) is a strict prefix of the
-- unique key task_usage_task_id_provider_model_key (task_id, provider, model),
-- and idx_task_usage_task_covering (migration 838) also leads with task_id, so
-- every task_id lookup keeps an index without it.
DROP INDEX CONCURRENTLY IF EXISTS idx_task_usage_task_id;
