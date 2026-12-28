-- Restore the functions of 558, 746 and 754, then drop the actor columns.
CREATE OR REPLACE FUNCTION record_issue_child_event() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE old_closed boolean; new_closed boolean; source uuid;
BEGIN
 source := NULLIF(current_setting('multica.source_task_id',true),'')::uuid;
 IF TG_OP='INSERT' THEN
  INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'attached',source);
  RETURN NULL;
 END IF;
 IF OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id THEN
  IF OLD.parent_issue_id IS NOT NULL THEN
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id) VALUES(OLD.workspace_id,OLD.parent_issue_id,OLD.id,'detached',source);
  END IF;
  IF NEW.parent_issue_id IS NOT NULL THEN
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'attached',source);
  END IF;
  RETURN NULL;
 END IF;
 IF OLD.status IS DISTINCT FROM NEW.status THEN
  new_closed := NEW.status IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status s WHERE s.workspace_id=NEW.workspace_id AND s.key=NEW.status AND s.category IN ('done','closed'));
  old_closed := OLD.status IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status s WHERE s.workspace_id=OLD.workspace_id AND s.key=OLD.status AND s.category IN ('done','closed'));
  IF new_closed AND NOT old_closed THEN
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'closed',source);
  ELSIF old_closed AND NOT new_closed THEN
   INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'reopened',source);
  END IF;
 END IF;
 IF OLD.stage IS DISTINCT FROM NEW.stage THEN
  INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id) VALUES(NEW.workspace_id,NEW.parent_issue_id,NEW.id,'restaged',source);
 END IF;
 RETURN NULL;
END $$;

DROP FUNCTION IF EXISTS arm_issue_blocker_wakeup(uuid,uuid,uuid);
CREATE OR REPLACE FUNCTION arm_issue_blocker_wakeup(ws uuid, target uuid) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE facts jsonb;
BEGIN
 IF NOT issue_has_open_blockers(ws,target) THEN
  UPDATE issue_wakeup SET next_fire_at=clock_timestamp() WHERE issue_id=target AND workspace_id=ws AND system_rule='blockers_done';
  RETURN;
 END IF;
 SELECT jsonb_agg(jsonb_build_object('id',i.id,'identifier',w.issue_prefix||'-'||i.number,'title',i.title,'status',i.status,'via',b.via,'project_id',i.project_id,'private',EXISTS(SELECT 1 FROM project p WHERE p.id=i.project_id AND p.visibility='private'))) INTO facts
 FROM effective_issue_blocker b JOIN issue i ON i.id=b.blocker_issue_id AND i.workspace_id=ws
 JOIN workspace w ON w.id=ws WHERE b.workspace_id=ws AND b.issue_id=target;
 INSERT INTO issue_wakeup(id,workspace_id,issue_id,instruction,kind,mode,event_types,timezone,condition,condition_state,enabled,system_rule,next_fire_at)
 VALUES(gen_random_uuid(),ws,target,'','event','continuous',ARRAY['issue.status_changed'],'UTC',jsonb_build_object('type','blockers_done','blockers',facts),'',true,'blockers_done',clock_timestamp())
 ON CONFLICT (issue_id,system_rule) WHERE system_rule IS NOT NULL
 DO UPDATE SET condition=EXCLUDED.condition,condition_state='',next_fire_at=clock_timestamp();
END $$;

CREATE OR REPLACE FUNCTION record_issue_blocker_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE ws uuid; target uuid; candidate uuid;
BEGIN
 IF TG_OP='DELETE' THEN ws:=OLD.workspace_id; target:=OLD.issue_id;
 ELSE ws:=NEW.workspace_id; target:=NEW.issue_id;
  PERFORM check_issue_blocker_graph(ws,target);
 END IF;
 PERFORM arm_issue_blocker_wakeup(ws,target);
 RETURN NULL;
END $$;

CREATE OR REPLACE FUNCTION record_issue_stage_blockers() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE candidate uuid; previous_parent uuid;
BEGIN
 IF TG_OP='INSERT' AND NEW.parent_issue_id IS NULL THEN RETURN NULL; END IF;
 IF TG_OP='UPDATE' THEN previous_parent:=OLD.parent_issue_id; END IF;
 IF TG_OP='UPDATE' AND NEW.parent_issue_id IS NOT DISTINCT FROM OLD.parent_issue_id
  AND NEW.stage IS NOT DISTINCT FROM OLD.stage AND NEW.status IS NOT DISTINCT FROM OLD.status THEN RETURN NULL; END IF;
 IF TG_OP='INSERT' OR NEW.parent_issue_id IS DISTINCT FROM OLD.parent_issue_id OR NEW.stage IS DISTINCT FROM OLD.stage THEN
  PERFORM check_issue_blocker_graph(NEW.workspace_id,NEW.id);
 END IF;
 FOR candidate IN
  SELECT NEW.id UNION
  SELECT b.issue_id FROM issue_blocker b WHERE b.workspace_id=NEW.workspace_id AND b.blocker_issue_id=NEW.id UNION
  SELECT i.id FROM issue i WHERE i.workspace_id=NEW.workspace_id AND (i.parent_issue_id=NEW.parent_issue_id OR i.parent_issue_id=previous_parent) AND i.stage IS NOT NULL
 LOOP
  PERFORM arm_issue_blocker_wakeup(NEW.workspace_id,candidate);
 END LOOP;
 RETURN NULL;
END $$;

CREATE OR REPLACE FUNCTION record_deleted_child_event() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE candidate uuid;
BEGIN
 IF NOT EXISTS(SELECT 1 FROM issue WHERE id=OLD.parent_issue_id AND workspace_id=OLD.workspace_id) THEN RETURN NULL; END IF;
 INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id)
 VALUES(OLD.workspace_id,OLD.parent_issue_id,OLD.id,'detached',NULLIF(current_setting('multica.source_task_id',true),'')::uuid);
 FOR candidate IN SELECT id FROM issue WHERE workspace_id=OLD.workspace_id AND parent_issue_id=OLD.parent_issue_id AND stage IS NOT NULL
 LOOP PERFORM arm_issue_blocker_wakeup(OLD.workspace_id,candidate); END LOOP;
 RETURN NULL;
END $$;

UPDATE issue_wakeup SET condition=condition-'released_by' WHERE system_rule='blockers_done' AND condition ? 'released_by';
ALTER TABLE issue_wakeup DROP COLUMN IF EXISTS instruction_updated_by;
ALTER TABLE issue_child_event DROP COLUMN IF EXISTS actor_id, DROP COLUMN IF EXISTS actor_type;
