-- Record who made the changes a platform wakeup rule reacts to, so the rule can
-- apply the agent's own invocation policy to that person (MUL-12099).
--
-- Additive and nullable: a server from before this migration keeps reading and
-- writing these rows, and a row without an actor reads as "nobody recorded".
ALTER TABLE issue_child_event
 ADD COLUMN IF NOT EXISTS actor_type text,
 ADD COLUMN IF NOT EXISTS actor_id uuid;

-- Who last changed the rule's instruction on this issue. NULL for rules nobody
-- changed since this migration.
ALTER TABLE issue_wakeup ADD COLUMN IF NOT EXISTS instruction_updated_by uuid;

-- Same as 558, plus the actor.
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

-- Same as 746, plus released_by: whose change ended the wait, and on which
-- issue. The first change that ended it stays until the issue waits again,
-- because every later change to a related issue passes through here too.
-- Replaces the two-argument function; callers that pass two still resolve.
DROP FUNCTION IF EXISTS arm_issue_blocker_wakeup(uuid,uuid);
CREATE OR REPLACE FUNCTION arm_issue_blocker_wakeup(ws uuid, target uuid, changed uuid DEFAULT NULL) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE facts jsonb;
BEGIN
 IF NOT issue_has_open_blockers(ws,target) THEN
  UPDATE issue_wakeup SET next_fire_at=clock_timestamp(),
   condition=CASE WHEN condition ? 'released_by' THEN condition ELSE condition || jsonb_build_object('released_by',jsonb_build_object(
    'issue_id',changed,
    'actor_type',NULLIF(current_setting('multica.actor_type',true),''),
    'actor_id',NULLIF(current_setting('multica.actor_id',true),''),
    'source_task_id',NULLIF(current_setting('multica.source_task_id',true),''))) END
  WHERE issue_id=target AND workspace_id=ws AND system_rule='blockers_done';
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

-- The three callers below only add the issue whose change they record.
CREATE OR REPLACE FUNCTION record_issue_blocker_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE ws uuid; target uuid; blocker uuid;
BEGIN
 IF TG_OP='DELETE' THEN ws:=OLD.workspace_id; target:=OLD.issue_id; blocker:=OLD.blocker_issue_id;
 ELSE ws:=NEW.workspace_id; target:=NEW.issue_id; blocker:=NEW.blocker_issue_id;
  PERFORM check_issue_blocker_graph(ws,target);
 END IF;
 PERFORM arm_issue_blocker_wakeup(ws,target,blocker);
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
  PERFORM arm_issue_blocker_wakeup(NEW.workspace_id,candidate,NEW.id);
 END LOOP;
 RETURN NULL;
END $$;

CREATE OR REPLACE FUNCTION record_deleted_child_event() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE candidate uuid;
BEGIN
 IF NOT EXISTS(SELECT 1 FROM issue WHERE id=OLD.parent_issue_id AND workspace_id=OLD.workspace_id) THEN RETURN NULL; END IF;
 INSERT INTO issue_child_event(workspace_id,parent_id,child_id,kind,source_task_id,actor_type,actor_id)
 VALUES(OLD.workspace_id,OLD.parent_issue_id,OLD.id,'detached',NULLIF(current_setting('multica.source_task_id',true),'')::uuid,
  NULLIF(current_setting('multica.actor_type',true),''),NULLIF(current_setting('multica.actor_id',true),'')::uuid);
 FOR candidate IN SELECT id FROM issue WHERE workspace_id=OLD.workspace_id AND parent_issue_id=OLD.parent_issue_id AND stage IS NOT NULL
 LOOP PERFORM arm_issue_blocker_wakeup(OLD.workspace_id,candidate,OLD.id); END LOOP;
 RETURN NULL;
END $$;
