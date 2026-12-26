SET LOCAL lock_timeout = '2s';

DROP TRIGGER IF EXISTS record_child_run_end ON agent_task_queue;
DROP FUNCTION IF EXISTS record_child_run_end();

-- As in 1045.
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
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'closed',source,who_type,who);
  ELSIF old_closed AND NOT new_closed THEN
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'reopened',source,who_type,who);
  END IF;
 END IF;
 IF OLD.stage IS DISTINCT FROM NEW.stage THEN
  INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'restaged',source,who_type,who);
 END IF;
 RETURN NULL;
END $$;

DROP FUNCTION IF EXISTS child_rule_reads_delivery(uuid,uuid);

-- The narrower check cannot hold the new kinds. They only matter to rules that
-- read delivery, which this schema no longer supports.
DELETE FROM issue_child_event WHERE kind IN ('changed','ran');
ALTER TABLE issue_child_event
 DROP CONSTRAINT IF EXISTS issue_child_event_kind_check,
 ADD CONSTRAINT issue_child_event_kind_check
  CHECK (kind IN ('closed','reopened','attached','detached','restaged')) NOT VALID,
 DROP COLUMN IF EXISTS previous_status;
