-- Report-backs: a delegating chat or issue waits for an explicit hand-back
-- from the agent it delegated an issue to. A wakeup with a report condition
-- gets one row here when it is created; the row's id is the report ID the
-- delegate calls back with (`multica report-back <id>`), authorized by the
-- calling run's own agent and issue, not by a bearer token.
--
-- Progress notes are kept on the row and wake nobody. The first final report
-- (done, blocked or needs_decision) is stored, wakes the waiting rule and ends
-- it. If the delegated issue closes without one, the waiting rule wakes once
-- with "closed without report" and ends; a status change on the delegated
-- issue only prompts that evaluation, so nothing polls in between.
--
-- waiter_kind names the table wakeup_id points into. No foreign keys (repo
-- rule): a report whose rule is gone is refused and swept with old rows.
CREATE TABLE IF NOT EXISTS report_back (
    id UUID PRIMARY KEY,
    workspace_id UUID NOT NULL,
    issue_id UUID NOT NULL,
    waiter_kind TEXT NOT NULL CHECK (waiter_kind IN ('issue', 'chat')),
    wakeup_id UUID NOT NULL,
    delegate_agent_id UUID,
    progress JSONB NOT NULL DEFAULT '[]'::jsonb,
    final_status TEXT CHECK (final_status IN ('done', 'blocked', 'needs_decision')),
    final_summary TEXT,
    final_agent_id UUID,
    final_task_id UUID,
    final_at TIMESTAMPTZ,
    -- The watchdog: a platform-side check at watchdog_at. While the delegate
    -- shows activity (a run queued or active, its own enabled wakeup on the
    -- issue, or a run ending or a comment within activity_seconds) it moves
    -- itself on by watchdog_seconds without waking anyone, up to 14 days from
    -- watchdog_started_at. A stall, or reaching that cap, wakes the waiter
    -- once and turns the watchdog off until the waiter re-arms it.
    -- watchdog_log keeps the latest extensions and wakes for inspection.
    watchdog_seconds INTEGER,
    activity_seconds INTEGER,
    watchdog_at TIMESTAMPTZ,
    watchdog_started_at TIMESTAMPTZ,
    watchdog_extensions INTEGER NOT NULL DEFAULT 0,
    watchdog_wakes INTEGER NOT NULL DEFAULT 0,
    watchdog_log JSONB NOT NULL DEFAULT '[]'::jsonb,
    -- A watchdog wake that has not reached its waiter yet: its fingerprint and
    -- facts, kept until the waiter's turn (chat) or durable input (issue) is
    -- committed, so a failed enqueue retries the notice instead of losing it.
    watchdog_notice JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- A status change on a delegated issue prompts its waiting rules to look
-- again: an issue rule gets a hint receipt (as a same-issue event would), a
-- chat wakeup is moved up to now. Only waiting reports on that issue are read
-- (idx_report_back_waiting, built in 844).
CREATE OR REPLACE FUNCTION hint_report_back_waiters() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM report_back WHERE issue_id=NEW.id AND final_at IS NULL) THEN RETURN NEW; END IF;
 INSERT INTO issue_wakeup_receipt(id,wakeup_id,revision,event_key,event_type,payload)
  SELECT gen_random_uuid(),w.id,w.revision,'report-issue:'||NEW.id::text||':'||NEW.revision::text,'report.issue_status',
         jsonb_build_object('issue_id',NEW.id,'status',NEW.status)
  FROM report_back r JOIN issue_wakeup w ON w.id=r.wakeup_id
  WHERE r.issue_id=NEW.id AND r.final_at IS NULL AND r.waiter_kind='issue' AND w.enabled
 ON CONFLICT DO NOTHING;
 UPDATE chat_wakeup SET next_eval_at=now()
  WHERE status='active' AND id IN (SELECT r.wakeup_id FROM report_back r WHERE r.issue_id=NEW.id AND r.final_at IS NULL AND r.waiter_kind='chat');
 RETURN NEW;
END $$;
CREATE TRIGGER hint_report_back_waiters AFTER UPDATE OF status ON issue FOR EACH ROW
 WHEN (OLD.status IS DISTINCT FROM NEW.status) EXECUTE FUNCTION hint_report_back_waiters();
