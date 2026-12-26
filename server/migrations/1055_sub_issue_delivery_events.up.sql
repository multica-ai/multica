-- Lets a parent's child_done rule wake its assignee when its sub-issues have
-- delivered, not only when they close (MUL-11217). Closing is already recorded
-- (558, 1045); this adds the two changes delivery also depends on:
--
--   changed: a sub-issue's status changed without closing or reopening it, or
--            a run of it was cancelled before it started
--   ran:     a run on a sub-issue ended; source_task_id is that run
--
-- Both are recorded only for a parent whose rule reads delivery, so every other
-- parent writes and processes exactly what it did before.
--
-- One ALTER, so ACCESS EXCLUSIVE is acquired once. The new column is nullable
-- and the wider CHECK is NOT VALID, so nothing is scanned under that lock:
-- every existing row satisfies the narrower check it replaces. 1056 validates.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue_child_event
 ADD COLUMN IF NOT EXISTS previous_status text,
 DROP CONSTRAINT IF EXISTS issue_child_event_kind_check,
 ADD CONSTRAINT issue_child_event_kind_check
  CHECK (kind IN ('closed','reopened','attached','detached','restaged','changed','ran')) NOT VALID;

-- A parent's own rule decides, also that it is off; without one yet, the
-- workspace default it will be created with does.
CREATE OR REPLACE FUNCTION child_rule_reads_delivery(ws uuid, parent uuid) RETURNS boolean
LANGUAGE plpgsql STABLE AS $$
DECLARE reads boolean;
BEGIN
 SELECT enabled AND condition->>'timing'='delivered' INTO reads FROM issue_wakeup
 WHERE issue_id=parent AND system_rule='child_done';
 IF NOT FOUND THEN
  SELECT settings->>'system_wakeup_child_done_timing'='delivered'
   AND settings->'system_wakeup_child_done' IS DISTINCT FROM 'false'::jsonb
  INTO reads FROM workspace WHERE id=ws;
 END IF;
 RETURN COALESCE(reads,false);
END $$;

-- Same as 1045, plus previous_status and the 'changed' kind.
CREATE OR REPLACE FUNCTION record_issue_child_event() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE old_closed boolean; new_closed boolean; source uuid; who_type text; who uuid;
BEGIN
 source := NULLIF(current_setting('multica.source_task_id',true),'')::uuid;
 who_type := NULLIF(current_setting('multica.actor_type',true),'');
 who := NULLIF(current_setting('multica.actor_id',true),'')::uuid;
 IF TG_OP='INSERT' THEN
  INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'attached',source,who_type,who);
  RETURN NULL;
 END IF;
 IF OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id THEN
  IF OLD.parent_issue_id IS NOT NULL THEN
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id) VALUES(OLD.workspace_id,OLD.parent_issue_id,OLD.id,'detached',source,who_type,who);
  END IF;
  IF NEW.parent_issue_id IS NOT NULL THEN
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'attached',source,who_type,who);
  END IF;
  RETURN NULL;
 END IF;
 IF OLD.status IS DISTINCT FROM NEW.status THEN
  new_closed := NEW.status IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status s WHERE s.workspace_id=NEW.workspace_id AND s.key=NEW.status AND s.category IN ('done','closed'));
  old_closed := OLD.status IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status s WHERE s.workspace_id=OLD.workspace_id AND s.key=OLD.status AND s.category IN ('done','closed'));
  IF new_closed AND NOT old_closed THEN
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id,previous_status) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'closed',source,who_type,who,OLD.status);
  ELSIF old_closed AND NOT new_closed THEN
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id,previous_status) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'reopened',source,who_type,who,OLD.status);
  ELSIF NOT new_closed AND child_rule_reads_delivery(NEW.workspace_id,NEW.parent_issue_id) THEN
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id,previous_status) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'changed',source,who_type,who,OLD.status);
  END IF;
 END IF;
 IF OLD.stage IS DISTINCT FROM NEW.stage THEN
  INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'restaged',source,who_type,who);
 END IF;
 RETURN NULL;
END $$;

-- The actor is the agent whose run ended, whoever wrote the row: that run is
-- what the parent hears about.
CREATE OR REPLACE FUNCTION record_child_run_end() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE ws uuid; parent uuid;
BEGIN
 SELECT workspace_id,parent_issue_id INTO ws,parent FROM issue WHERE id=NEW.issue_id;
 IF parent IS NULL OR NOT child_rule_reads_delivery(ws,parent) THEN RETURN NULL; END IF;
 INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id)
 VALUES(ws,parent,NEW.issue_id,CASE WHEN NEW.status='cancelled' AND NEW.started_at IS NULL THEN 'changed' ELSE 'ran' END,NEW.id,'agent',NEW.agent_id);
 RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS record_child_run_end ON agent_task_queue;
CREATE TRIGGER record_child_run_end AFTER UPDATE OF status ON agent_task_queue FOR EACH ROW
 WHEN (NEW.issue_id IS NOT NULL AND NEW.status IS DISTINCT FROM OLD.status AND NEW.status IN ('completed','failed','cancelled'))
 EXECUTE FUNCTION record_child_run_end();
