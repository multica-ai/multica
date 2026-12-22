-- Stop the hourly usage rollup tick from deleting queue rows by age
-- (MUL-11713).
--
-- 272's tick ends with prune_task_usage_hourly_dirty(), which deletes every
-- task_usage_hourly_dirty row enqueued more than 7 days ago. Before 907 the
-- tick had already recomputed and deleted every queue row enqueued before the
-- new watermark, so the prune only met rows the tick had not reached. 907 caps
-- a tick at 6 hours and leaves the rest for rollup_task_usage_hourly_drain(),
-- so the prune also deleted rows whose hours had not been recomputed: a backlog
-- older than 7 days, or a catch-up more than 7 days behind. A queue row is the
-- only record of the changes the updated_at window cannot see (an issue moved
-- to another project or deleted, a task moved to another runtime or squad, a
-- task_usage row deleted), so those hours stayed wrong in task_usage_hourly.
--
-- This is 907's tick without the prune. A queue row now leaves the queue only
-- in the statement that recomputes its hour (rollup_task_usage_hourly_batch).
-- The queue stays bounded without it: a row is unique per hour and key, so a
-- key dirtied again only moves its enqueued_at, and a workspace's rows go with
-- the workspace. prune_task_usage_hourly_dirty() itself is kept; nothing calls
-- it any more.
--
-- 907's batch function still holds a deferred row's enqueued_at at
-- now() - 6 days or later so that this prune could not delete it. That only
-- delays such a row until the watermark passes it, so it is left as it is.

CREATE OR REPLACE FUNCTION rollup_task_usage_hourly()
RETURNS BIGINT
LANGUAGE plpgsql
SET jit = off
AS $$
DECLARE
    v_lock_ok BOOLEAN;
    v_from    TIMESTAMPTZ;
    v_to      TIMESTAMPTZ;
    v_rows    BIGINT := 0;
BEGIN
    SELECT pg_try_advisory_xact_lock(4246) INTO v_lock_ok;
    IF NOT v_lock_ok THEN
        RETURN 0;
    END IF;

    BEGIN
        UPDATE task_usage_hourly_rollup_state
           SET last_run_started_at = now(),
               last_error          = NULL
         WHERE id = 1
        RETURNING watermark_at INTO v_from;

        -- Cap each tick at a one-day window (see 272). The hours the window
        -- finds beyond the batch cap are queued, not dropped.
        v_to := LEAST(now() - INTERVAL '5 minutes', v_from + INTERVAL '1 day');

        IF v_from < v_to THEN
            v_rows := rollup_task_usage_hourly_batch(v_from, v_to, 6);

            UPDATE task_usage_hourly_rollup_state
               SET watermark_at         = v_to,
                   last_run_finished_at = now(),
                   last_run_rows        = v_rows
             WHERE id = 1;
        ELSE
            UPDATE task_usage_hourly_rollup_state
               SET last_run_finished_at = now(),
                   last_run_rows        = 0
             WHERE id = 1;
        END IF;
    EXCEPTION WHEN OTHERS THEN
        UPDATE task_usage_hourly_rollup_state
           SET last_error           = SQLERRM,
               last_run_finished_at = now()
         WHERE id = 1;
        RAISE;
    END;

    RETURN v_rows;
END;
$$;
